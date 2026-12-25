package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"golang.org/x/sys/unix"
)

func TestToolOutputPreviewLimits(t *testing.T) {
	workspace, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := (&tools.Registry{}).WithTool(tools.Tool{
		Definition:  llm.ToolDefinition{Name: "Small", Description: "return text"},
		Handler:     func(context.Context, llm.ToolCall) (string, error) { return "", nil },
		OutputLimit: 1024,
	})
	loop := &AgentLoop{toolRegistry: registry, toolOutput: toolOutputStore{workspace: workspace, session: "session"}}
	atLimit := strings.Repeat("x", tools.MaxToolOutputBytes)
	for _, tc := range []struct {
		name, tool, content string
		limit               int
		saved               bool
	}{
		{"at limit", "Bash", atLimit, tools.MaxToolOutputBytes, false},
		{"one byte over", "Bash", atLimit + "!", tools.MaxToolOutputBytes, true},
		{"UTF-8", "Bash", "head\n" + strings.Repeat("🙂", tools.MaxToolOutputBytes) + "\ntail", tools.MaxToolOutputBytes, true},
		{"small limit", "Small", strings.Repeat("hello\n", 200), 1024, true},
		{"Read pages itself", "Read", atLimit + "!", len(atLimit) + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preview, path := loop.previewToolOutput(llm.ToolCall{Name: tc.tool}, tc.content)
			if len(preview) > tc.limit || !utf8.ValidString(preview) {
				t.Fatalf("invalid preview of %d bytes", len(preview))
			}
			if !tc.saved {
				if preview != tc.content || path != "" {
					t.Fatal("self-limited or small result was modified")
				}
				return
			}
			if !strings.Contains(preview, path) || !strings.Contains(preview, "Search it with Grep") {
				t.Fatal("preview has no retrieval instructions")
			}
			if tc.name == "UTF-8" && (!strings.HasPrefix(preview, "head\n") || !strings.HasSuffix(preview, "\ntail")) {
				t.Fatal("preview lost head or tail")
			}
			want := filepath.Join(sandbox.ToolOutputDir(workspace), "session", fmt.Sprintf("%s-%x.txt", tc.tool, sha256.Sum256([]byte(tc.content))))
			if path != want {
				t.Fatalf("path = %q, want %q", path, want)
			}
			assertSavedToolOutput(t, path, tc.content)
			_, reused := loop.previewToolOutput(llm.ToolCall{Name: tc.tool}, tc.content)
			if reused != path {
				t.Fatalf("repeat output path = %q, want %q", reused, path)
			}
		})
	}
	root := sandbox.ToolOutputDir(workspace)
	for _, dir := range []string{filepath.Dir(root), root, filepath.Join(root, "session")} {
		assertOutputMode(t, dir, 0o700)
	}
	assertSavedToolOutput(t, filepath.Join(root, ".gitignore"), "*\n")
}

func assertOutputMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != mode {
		t.Fatalf("%s mode = %o, want %o", path, info.Mode().Perm(), mode)
	}
}

func assertSavedToolOutput(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("saved output at %q: got %d bytes, want %d, error %v", path, len(data), len(want), err)
	}
	assertOutputMode(t, path, 0o600)
}

func TestSavedFilesKeepTheirBytesAndExpire(t *testing.T) {
	store := toolOutputStore{workspace: t.TempDir(), session: "session"}
	data := "\x89PNG\x00\xff" + strings.Repeat("x", maxToolOutputFile)
	path, err := store.saveFile("WebFetch", ".png", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Ext(path) != ".png" {
		t.Errorf("saved as %q, want a .png file", path)
	}
	assertSavedToolOutput(t, path, data)
	if err := store.initialize(time.Now().Add(toolOutputRetention + time.Hour)); err != nil {
		t.Fatal(err)
	}
	assertMissingOutput(t, path)
}

func TestToolOutputStorageCapsAndRetention(t *testing.T) {
	store := toolOutputStore{workspace: t.TempDir(), session: "session"}
	loop := &AgentLoop{toolRegistry: &tools.Registry{}, toolOutput: store}
	now := time.Now()
	var paths []string
	for i := range 6 {
		data := fmt.Sprintf("%d", i) + strings.Repeat("x", maxToolOutputFile)
		preview, path := loop.previewToolOutput(llm.ToolCall{Name: "Custom"}, data)
		if !strings.Contains(preview, "saved file is incomplete (10 MiB") {
			t.Fatal("missing file limit note")
		}
		assertSavedToolOutput(t, path, data[:maxToolOutputFile])
		at := now.Add(time.Duration(i-6) * time.Hour)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	assertMissingOutput(t, paths[0])
	for _, path := range paths[1:] {
		assertOutputMode(t, path, 0o600)
	}
	old := now.Add(-toolOutputRetention - time.Hour)
	if err := os.Chtimes(paths[2], old, old); err != nil {
		t.Fatal(err)
	}
	other := toolOutputStore{workspace: store.workspace, session: "other"}
	if err := other.initialize(now); err != nil {
		t.Fatal(err)
	}
	assertMissingOutput(t, paths[2])
	assertOutputMode(t, paths[1], 0o600)

	for _, tc := range []struct{ tool, marker, notice string }{
		{"Bash", sandbox.OutputLimitNotice, "sandbox 1 MiB"},
		{"WebFetch", tools.HTTPOutputLimitNotice, "HTTP 1 MiB"},
	} {
		preview, path := loop.previewToolOutput(llm.ToolCall{Name: tc.tool}, strings.Repeat("o", 1<<20)+"\n"+tc.marker)
		if path == "" || !strings.Contains(preview, "saved file is incomplete ("+tc.notice) {
			t.Errorf("%s preview missing its capture limit note", tc.tool)
		}
		quoted := "const notice = \"" + tc.marker + "\"\n" + strings.Repeat("o", tools.MaxToolOutputBytes)
		if preview, _ := loop.previewToolOutput(llm.ToolCall{Name: tc.tool}, quoted); strings.Contains(preview, "saved file is incomplete") {
			t.Errorf("%s output that quotes the capture limit notice is called incomplete", tc.tool)
		}
	}
}

func TestSavingNamesTheFolderItCouldNotOpen(t *testing.T) {
	workspace := mustRealPath(t, t.TempDir())
	if err := os.Symlink(t.TempDir(), filepath.Join(workspace, ".caretz")); err != nil {
		t.Fatal(err)
	}
	_, err := toolOutputStore{workspace: workspace, session: "session"}.save("Bash", "output")
	if err == nil || !strings.Contains(err.Error(), filepath.Join(workspace, ".caretz")) {
		t.Fatalf("error %v doesn't name the linked folder", err)
	}
}

func mustRealPath(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// A sandboxed command can hold the storage lock through a read-only handle.
func TestSavingGivesUpOnAHeldLock(t *testing.T) {
	store := toolOutputStore{workspace: t.TempDir(), session: "session"}
	first, err := store.save("Bash", "first")
	if err != nil {
		t.Fatal(err)
	}
	holder, err := os.Open(filepath.Dir(filepath.Dir(first)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	if err := unix.Flock(int(holder.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}

	logger := log.New()
	logged := make(chan string, 1)
	logger.SetSender(func(_, content string) { logged <- content })
	loop := &AgentLoop{toolRegistry: &tools.Registry{}, toolOutput: store, logger: logger}
	done := make(chan string, 1)
	go func() {
		preview, path := loop.previewToolOutput(llm.ToolCall{Name: "Bash"}, strings.Repeat("x", tools.MaxToolOutputBytes+1))
		done <- path + preview
	}()
	select {
	case got := <-done:
		if !strings.Contains(got, "Full output was not saved.") {
			t.Fatalf("preview with a held lock: %.200q", got)
		}
		select {
		case line := <-logged:
			if !strings.Contains(line, errToolOutputLocked.Error()) {
				t.Fatalf("log line %q doesn't say why saving failed", line)
			}
		default:
			t.Fatal("the failed save wasn't logged")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("saving a tool result waited for a held lock")
	}

	if err := unix.Flock(int(holder.Fd()), unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	if _, err := store.save("Bash", "second"); err != nil {
		t.Fatalf("save after the lock was released: %v", err)
	}
}

func TestSessionStartupCleanupUsesClockAndSkipsLockedStore(t *testing.T) {
	store := toolOutputStore{workspace: t.TempDir(), session: "prior"}
	now := time.Date(2020, time.January, 10, 0, 0, 0, 0, time.UTC)
	saveAt := func(content string, age time.Duration) string {
		t.Helper()
		path, err := store.save("Bash", content)
		if err != nil {
			t.Fatal(err)
		}
		at := now.Add(-age)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
		return path
	}
	old := saveAt("expired output", toolOutputRetention+time.Hour)
	recent := saveAt("recent output", toolOutputRetention-time.Hour)
	base := t.TempDir()
	start := func(id string) error {
		session, err := NewAgentSession("test", id, SessionParams{
			BaseDir: base, WorkspaceDir: store.workspace, Provider: &mockProvider{},
			Now: func() time.Time { return now },
		})
		if err != nil {
			return err
		}
		return session.Close()
	}
	root, err := store.openRoot(toolOutputLockWait)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	})
	started := make(chan error, 1)
	go func() { started <- start("locked") }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session startup waited for the tool output lock")
	}
	assertSavedToolOutput(t, old, "expired output")
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if err := start("unlocked"); err != nil {
		t.Fatal(err)
	}
	assertMissingOutput(t, old)
	assertSavedToolOutput(t, recent, "recent output")
}

func assertMissingOutput(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%q should be missing, got %v", path, err)
	}
}

func TestToolOutputRefusesSymlinks(t *testing.T) {
	content := strings.Repeat("x", tools.MaxToolOutputBytes+1)
	outputFile := fmt.Sprintf(".caretz/tool-output/session/Bash-%x.txt", sha256.Sum256([]byte(content)))
	for _, name := range []string{".caretz", ".caretz/tool-output", ".caretz/tool-output/session", outputFile} {
		t.Run(name, func(t *testing.T) {
			workspace, _ := workspaceWithSymlinkedParent(t)
			outside := t.TempDir()
			link := filepath.Join(workspace, name)
			if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
				t.Fatal(err)
			}
			target := outside
			if name == outputFile {
				target = filepath.Join(outside, "existing.txt")
				if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			registry := &tools.Registry{WorkspaceDir: workspace}
			loop := &AgentLoop{toolRegistry: registry, toolOutput: toolOutputStore{workspace: workspace, session: "session"}, logger: log.New()}
			preview, path := loop.previewToolOutput(llm.ToolCall{Name: "Bash"}, content)
			if path != "" || !strings.Contains(preview, "Full output was not saved") {
				t.Fatal("did not report refused storage")
			}
			args, err := json.Marshal(map[string]string{"file_path": outputFile})
			if err != nil {
				t.Fatal(err)
			}
			_, err = registry.HandleToolCallContext(t.Context(), llm.ToolCall{Name: "Read", ID: "read", Arguments: string(args)})
			if err == nil || !strings.Contains(err.Error(), "symlink in path not allowed") {
				t.Errorf("Read should refuse a link inside the workspace, got %v", err)
			}
			if name == outputFile {
				assertSavedToolOutput(t, target, content)
				return
			}
			entries, err := os.ReadDir(outside)
			if err != nil || len(entries) != 0 {
				t.Fatalf("outside directory changed: %v, %v", entries, err)
			}
		})
	}
}

func workspaceWithSymlinkedParent(t *testing.T) (alias, canonical string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	canonical = filepath.Join(parent, "workspace")
	if err := os.Mkdir(canonical, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(parent, link); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(link, "workspace"), canonical
}

func TestSavedToolOutputUnderSymlinkedWorkspaceParent(t *testing.T) {
	workspace, canonical := workspaceWithSymlinkedParent(t)
	registry := &tools.Registry{WorkspaceDir: workspace}
	session, err := NewAgentSession("test", "output", SessionParams{
		BaseDir: t.TempDir(), WorkspaceDir: workspace, Provider: &mockProvider{}, ToolRegistry: registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	closeToolOutputTestSession(t, session)
	content := strings.Repeat("saved line\n", 3000)
	preview, path := session.previewToolOutput(llm.ToolCall{Name: "Bash"}, content)
	rel := filepath.Join(".caretz", "tool-output", "output", fmt.Sprintf("Bash-%x.txt", sha256.Sum256([]byte(content))))
	if path != filepath.Join(canonical, rel) || !strings.Contains(preview, path) {
		t.Fatalf("preview did not identify the canonical saved file: %q", path)
	}
	assertSavedToolOutput(t, path, content)

	for _, readPath := range []string{path, filepath.Join(workspace, rel), rel} {
		args, err := json.Marshal(map[string]any{"file_path": readPath, "limit": 1})
		if err != nil {
			t.Fatal(err)
		}
		result, err := session.ToolRegistry().HandleToolCallContext(t.Context(), llm.ToolCall{
			Name: "Read", ID: "read", Arguments: string(args),
		})
		if err != nil || !strings.Contains(result.Content, "1: saved line") {
			t.Errorf("Read %q: %q, %v", readPath, result.Content, err)
		}
	}
}

func closeToolOutputTestSession(t *testing.T, session *AgentSession) {
	t.Helper()
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Error(err)
		}
	})
}

func TestAgentToolOutputResultPaths(t *testing.T) {
	content := "beginning\n" + strings.Repeat("data row\n", 6000) + "ending"
	for _, branch := range []string{"success", "error", "interrupted", "declined", "incognito", "symlink"} {
		t.Run(branch, func(t *testing.T) {
			workspace, base := t.TempDir(), t.TempDir()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx = tools.WithPermissionRequester(ctx, func(context.Context, llm.ToolCall, *tools.PermissionError) (bool, error) {
				return false, nil
			})
			registry := &tools.Registry{WorkspaceDir: workspace}
			if err := registry.RegisterTool(tools.Tool{
				Definition: llm.ToolDefinition{Name: "Report", Description: "return a report"},
				Handler: func(_ context.Context, call llm.ToolCall) (string, error) {
					switch branch {
					case "error":
						return "", errors.New(content)
					case "interrupted":
						cancel()
						return content, context.Canceled
					case "declined":
						return "unused output", &tools.PermissionError{Capability: tools.PermissionNetwork, Target: "example.com", Fallback: &llm.Message{
							Role: llm.RoleTool, ToolCallID: call.ID, Content: content,
						}}
					default:
						return content, nil
					}
				},
			}); err != nil {
				t.Fatal(err)
			}
			if branch == "symlink" {
				if err := os.Symlink(t.TempDir(), filepath.Join(workspace, ".caretz")); err != nil {
					t.Fatal(err)
				}
			}
			call := llm.ToolCall{ID: "report", Name: "Report", Arguments: "{}"}
			provider := &cacheGuardProvider{responses: []llm.Response{
				{ToolCalls: []llm.ToolCall{call}, Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}},
				{Content: "done", Message: llm.Message{Role: llm.RoleAssistant, Content: "done"}},
			}}
			params := SessionParams{
				BaseDir: base, WorkspaceDir: workspace, Provider: provider, ToolRegistry: registry,
				InMemorySessionStore: branch == "incognito", DisableCurrentDate: true,
			}
			session, err := NewAgentSession("test", "output", params)
			if err != nil {
				t.Fatal(err)
			}
			closeToolOutputTestSession(t, session)
			_, err = session.Call(ctx, "run report")
			if branch == "interrupted" {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("call err = %v, want cancellation", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			events, err := session.GetContextEvents()
			if err != nil {
				t.Fatal(err)
			}
			var path, preview string
			for _, event := range events {
				switch event.EventType {
				case eventing.LLMToolCallResultCreated:
					var data eventing.LLMToolCallResult
					if err := json.Unmarshal([]byte(event.Payload), &data); err != nil {
						t.Fatal(err)
					}
					path, preview = data.RawResultPath, data.Message.Content
				case eventing.LLMToolCallRecoveryResultCreated:
					var data eventing.RecoveryPayload
					if err := json.Unmarshal([]byte(event.Payload), &data); err != nil {
						t.Fatal(err)
					}
					path, preview = data.RawResultPath, data.Message
				}
			}
			if len(preview) > tools.MaxToolOutputBytes || !strings.Contains(preview, "Output too long") {
				t.Fatal("missing bounded tool preview")
			}
			if branch == "interrupted" {
				messages := session.GetContextMessages()
				if !slices.ContainsFunc(messages, func(msg llm.Message) bool {
					return msg.ToolCallID == call.ID && msg.Content == preview
				}) {
					t.Fatal("live interrupted result and history saw different previews")
				}
			} else {
				messages := provider.requests[1].Messages
				if messages[len(messages)-1].Content != preview {
					t.Fatal("model and history saw different previews")
				}
			}
			switch branch {
			case "incognito":
				assertMissingOutput(t, sandbox.ToolOutputDir(workspace))
				if path != "" || !strings.Contains(preview, "incognito") {
					t.Fatal("missing incognito notice")
				}
			case "symlink":
				if path != "" || !strings.Contains(preview, "not saved") {
					t.Fatal("missing save failure notice")
				}
			case "error":
				assertSavedToolOutput(t, path, "error: "+content)
			default:
				assertSavedToolOutput(t, path, content)
			}
			switch branch {
			case "success", "error", "declined", "interrupted":
				resumed, err := NewAgentSession("test", "output", params)
				if err != nil {
					t.Fatal(err)
				}
				closeToolOutputTestSession(t, resumed)
				for _, message := range resumed.GetContextMessages() {
					if message.ToolCallID == call.ID && message.Content == preview {
						return
					}
				}
				t.Fatal("resumed session lost the live preview")
			}
		})
	}
}

func TestSavedToolOutputReadableInPlanModeAndChild(t *testing.T) {
	workspace := t.TempDir()
	registry := (&tools.Registry{
		WorkspaceDir: workspace,
		RunSandboxedOptions: func(ctx context.Context, cwd, command string, opts sandbox.RunOptions) (string, string, error) {
			if !opts.ReadOnly {
				t.Error("plan command was not marked read-only")
			}
			return sandbox.RunUnsandboxed(ctx, cwd, command, opts)
		},
	}).WithPlanMode(true)
	provider := &cacheGuardProvider{}
	parent, err := NewAgentSession("test", "plan", SessionParams{
		BaseDir: t.TempDir(), WorkspaceDir: workspace, ToolRegistry: registry,
		Provider: provider, DisableCurrentDate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	closeToolOutputTestSession(t, parent)
	line := "middle of the saved result"
	content := strings.Repeat("rows before\n", 3000) + line + "\n" + strings.Repeat("rows after\n", 3000)
	_, path := parent.previewToolOutput(llm.ToolCall{Name: "Bash"}, content)
	assertSavedToolOutput(t, path, content)

	child, err := parent.NewChildSession("reviewer")
	if err != nil {
		t.Fatal(err)
	}
	closeToolOutputTestSession(t, child)
	call := func(name string, args map[string]any) llm.ToolCall {
		data, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return llm.ToolCall{Name: name, ID: name, Arguments: string(data)}
	}
	calls := []llm.ToolCall{
		call("Read", map[string]any{"file_path": path, "offset": 3001, "limit": 1}),
		call("Grep", map[string]any{"path": path, "pattern": line}),
		call("Bash", map[string]any{"command": "sed -n '3001p' " + tools.Shellquote(path)}),
	}
	for _, session := range []*AgentSession{parent, child} {
		for _, call := range calls {
			result, err := session.ToolRegistry().HandleToolCallContext(t.Context(), call)
			if err != nil || !strings.Contains(result.Content, line) {
				t.Errorf("session %s, %s: %q, %v", session.ChannelID(), call.Name, result.Content, err)
			}
		}
	}
}
