package tools

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/sandbox"
)

// A sandboxed command can replace a directory above a nested root with a link.
func TestNestedRootDoesNotFollowSwappedAncestor(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(base, alias); err != nil {
		t.Fatal(err)
	}
	workspace, shared, outside := filepath.Join(base, "workspace"), filepath.Join(base, "shared"), filepath.Join(base, "outside")
	secret := filepath.Join(outside, "skills", "token")
	for _, dir := range []string{workspace, shared, filepath.Dir(secret)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{workspace, shared} {
		if err := os.Symlink(outside, filepath.Join(dir, ".agents")); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, cwd string
		roots     []string
	}{
		{"in workspace", workspace, []string{filepath.Join(workspace, ".agents", "skills")}},
		{"in workspace spelled through an alias", filepath.Join(alias, "workspace"), []string{filepath.Join(workspace, ".agents", "skills")}},
		{"root spelled through an alias", workspace, []string{filepath.Join(alias, "workspace", ".agents", "skills")}},
		{"in another root", workspace, []string{filepath.Join(shared, ".agents", "skills"), shared}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{secret, filepath.Join(tc.roots[0], "token")} {
				if ok, _ := IsPathSafeInRoots(path, tc.cwd, tc.roots); ok {
					t.Errorf("allowed %s through a swapped ancestor", path)
				}
			}
		})
	}
}

// Links below an extra or approved folder are refused however access was given.
func TestFileToolsRefuseLinksBelowGrantedRoots(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace, shared, outside := filepath.Join(base, "workspace"), filepath.Join(base, "shared"), filepath.Join(base, "outside")
	for _, dir := range []string{workspace, shared, outside} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("private token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(shared, "sub")); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(shared, "sub", "secret.txt")
	approve := func(ctx context.Context) context.Context {
		return WithPermissionGrant(WithPermissionGrant(ctx, PermissionPathRead, shared, true), PermissionPathWrite, shared, true)
	}
	for name, tc := range map[string]struct {
		registry *Registry
		ctx      context.Context
	}{
		"writable root":   {&Registry{WorkspaceDir: workspace, WritableRoots: []string{shared}}, t.Context()},
		"both roots":      {&Registry{WorkspaceDir: workspace, ReadableRoots: []string{shared}, WritableRoots: []string{shared}}, t.Context()},
		"approved folder": {&Registry{WorkspaceDir: workspace}, approve(t.Context())},
	} {
		t.Run(name, func(t *testing.T) {
			tc.registry.FileSender = &recordingFileSender{}
			for tool, args := range map[string]map[string]any{
				"Read":     {"file_path": through},
				"Ls":       {"path": filepath.Dir(through)},
				"SendFile": {"file_path": through},
				"Write":    {"file_path": through, "content": "changed"},
				"Edit":     {"file_path": through, "old_string": "private", "new_string": "changed"},
			} {
				msg, err := tc.registry.HandleToolCallContext(tc.ctx, makeToolCall(tool, "call", args))
				if err == nil || !strings.Contains(err.Error(), "symlink in path not allowed") {
					t.Errorf("%s: result %q, error %v", tool, msg.Content, err)
				}
			}
			if data, err := os.ReadFile(secret); err != nil || string(data) != "private token" {
				t.Errorf("outside file = %q, error %v", data, err)
			}
			if _, err := tc.registry.HandleToolCallContext(tc.ctx, makeToolCall("Write", "ok", map[string]any{
				"file_path": filepath.Join(shared, "new", "file.txt"), "content": "ok",
			})); err != nil {
				t.Errorf("write inside the folder: %v", err)
			}
		})
	}
}

// The approval and the check both happen before the file is opened, so a file
// replaced after them must not be used.
func TestCheckedPathsRefuseLaterChanges(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(workspace, ".caretz", "config.json")
	notes := filepath.Join(workspace, "docs", "config.json")
	for _, path := range []string{config, notes} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(filepath.Base(filepath.Dir(path))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := (&Registry{WorkspaceDir: workspace}).WithSandboxConfig(sandbox.Config{})
	read, reason := r.readablePath(t.Context(), notes, workspace)
	if reason != "" {
		t.Fatal(reason)
	}
	write, reason := r.writablePath(t.Context(), notes, workspace)
	if reason != "" {
		t.Fatal(reason)
	}
	if data, err := read.ReadFile(); err != nil || string(data) != "docs" {
		t.Fatalf("before the change: %q, error %v", data, err)
	}
	for name, replace := range map[string]func() error{
		"link":      func() error { return os.Symlink(filepath.Join(workspace, ".caretz"), filepath.Dir(notes)) },
		"hard link": func() error { return errors.Join(os.Mkdir(filepath.Dir(notes), 0o755), os.Link(config, notes)) },
	} {
		t.Run(name, func(t *testing.T) {
			if err := errors.Join(os.RemoveAll(filepath.Dir(notes)), replace()); err != nil {
				t.Fatal(err)
			}
			if data, err := read.ReadFile(); err == nil {
				t.Errorf("read the hidden config: %q", data)
			}
			if err := write.WriteFile([]byte("changed"), 0o644); err == nil {
				t.Error("changed the hidden config")
			}
		})
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != ".caretz" {
		t.Errorf("hidden config = %q, error %v", data, err)
	}
}

func TestNestedRootStaysReadable(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, ".agents", "skills")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, reason := IsPathSafeInRoots(filepath.Join(root, "SKILL.md"), workspace, []string{root, root}); !ok {
		t.Fatalf("nested root rejected: %s", reason)
	}
}

func TestFileToolsCleanAbsoluteWorkspacePaths(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(root, "workspace")
	outside := filepath.Join(root, "outside")
	target := filepath.Join(outside, "inner")
	for _, path := range []string{workspace, target} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(workspace, "sub")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	// Preserve the parent component in the tool arguments.
	parentPath := link + string(filepath.Separator) + ".."
	filePath := parentPath + string(filepath.Separator) + "x.txt"
	outsideFile := filepath.Join(outside, "x.txt")
	const outsideContent = "outside fixture"
	const workspaceContent = "workspace fixture"

	writeFixture := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture(outsideFile, outsideContent)
	writeFixture(filepath.Join(outside, "existing.txt"), outsideContent)
	writeFixture(filepath.Join(outside, "image.png"), outsideContent)
	writeFixture(filepath.Join(outside, "write.txt"), outsideContent)
	writeFixture(filepath.Join(target, "x.txt"), outsideContent)
	writeFixture(filepath.Join(workspace, "existing.txt"), workspaceContent)

	assertFile := func(t *testing.T, path, want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Error(err)
			return
		}
		if string(data) != want {
			t.Errorf("%s contains %q, want %q", path, data, want)
		}
	}

	for _, tool := range []string{"Read", "Edit", "SendFile"} {
		t.Run(tool+" missing workspace file", func(t *testing.T) {
			sender := &recordingFileSender{}
			r := &Registry{WorkspaceDir: workspace, FileSender: sender}
			args := map[string]any{"file_path": filePath}
			if tool == "Edit" {
				args["old_string"], args["new_string"] = outsideContent, "changed"
			}
			msg, err := r.HandleToolCall(makeToolCall(tool, "missing", args))
			if err == nil || !strings.Contains(err.Error(), "file not found") {
				t.Errorf("error = %v, want file not found", err)
			}
			if strings.Contains(msg.Content, outsideContent) || len(sender.paths) != 0 {
				t.Errorf("outside file was returned or sent: result = %q, sends = %v", msg.Content, sender.paths)
			}
			assertFile(t, outsideFile, outsideContent)
		})
	}

	t.Run("Read existing workspace file", func(t *testing.T) {
		r := &Registry{WorkspaceDir: workspace}
		msg, err := r.HandleToolCall(makeToolCall("Read", "existing", map[string]any{
			"file_path": parentPath + string(filepath.Separator) + "existing.txt",
		}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(msg.Content, workspaceContent) || strings.Contains(msg.Content, outsideContent) {
			t.Errorf("Read result = %q, want only workspace content", msg.Content)
		}
	})

	t.Run("Write creates workspace file", func(t *testing.T) {
		r := &Registry{WorkspaceDir: workspace}
		if _, err := r.HandleToolCall(makeToolCall("Write", "write", map[string]any{
			"file_path": parentPath + string(filepath.Separator) + "write.txt",
			"content":   workspaceContent,
		})); err != nil {
			t.Fatal(err)
		}
		assertFile(t, filepath.Join(workspace, "write.txt"), workspaceContent)
		assertFile(t, filepath.Join(outside, "write.txt"), outsideContent)
	})

	t.Run("LocalImage makes no request for missing workspace image", func(t *testing.T) {
		r := &Registry{
			WorkspaceDir: workspace,
			ToolConfig: localImageToolConfig(LocalImageConfig{
				Endpoint: "http://localhost:8001/v1/chat/completions",
				Model:    "vision-model",
			}),
			HTTPClient: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Error("LocalImage sent a request for a missing workspace image")
				return nil, errors.New("unexpected image request")
			}),
		}
		_, err := r.HandleToolCall(makeToolCall("LocalImage", "image", map[string]any{
			"file_path": parentPath + string(filepath.Separator) + "image.png",
		}))
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("error = %v, want missing image file", err)
		}
	})

	t.Run("Ls lists workspace", func(t *testing.T) {
		r := &Registry{WorkspaceDir: workspace}
		msg, err := r.HandleToolCall(makeToolCall("Ls", "list", map[string]any{"path": parentPath}))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(msg.Content, "sub") || strings.Contains(msg.Content, "inner/") {
			t.Errorf("Ls result = %q, want workspace entries", msg.Content)
		}
	})

	for _, tool := range []string{"Find", "Grep"} {
		t.Run(tool+" passes cleaned path to command", func(t *testing.T) {
			var command string
			r := &Registry{
				WorkspaceDir: workspace,
				RunSandboxed: func(_, cmd string) (string, string, error) {
					if cmd != "command -v 'rg'" {
						command = cmd
					}
					return "", "", nil
				},
			}
			if _, err := r.HandleToolCall(makeToolCall(tool, "search", map[string]any{
				"path":    parentPath,
				"pattern": "existing.txt",
			})); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(command, Shellquote(workspace)) || strings.Contains(command, Shellquote(parentPath)) {
				t.Errorf("command = %q, want workspace path %q", command, workspace)
			}
		})
	}

	t.Run("Read refuses direct symlink path", func(t *testing.T) {
		r := &Registry{WorkspaceDir: workspace}
		_, err := r.HandleToolCall(makeToolCall("Read", "direct", map[string]any{
			"file_path": filepath.Join(link, "x.txt"),
		}))
		if err == nil || !strings.Contains(err.Error(), "symlink in path not allowed") {
			t.Errorf("error = %v, want symlink in path not allowed", err)
		}
	})
}
