package tools

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
				args["edits"] = []EditEntry{{OldText: outsideContent, NewText: "changed"}}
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
