package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/sandbox"
)

// gitFixture is a repository with a hidden file in its history. Its workspace
// is the app directory, so files above it are out of reach as well.
type gitFixture struct {
	t         *testing.T
	root      string
	workspace string
	registry  *Registry
	writable  []string
}

func newGitFixture(t *testing.T) *gitFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &gitFixture{t: t, root: root, workspace: filepath.Join(root, "app")}
	f.registry = &Registry{
		WorkspaceDir: f.workspace,
		HiddenPaths:  []string{filepath.Join(f.workspace, "secret.txt"), filepath.Join(f.workspace, "private")},
		RunSandboxedOptions: func(ctx context.Context, cwd, command string, opts sandbox.RunOptions) (string, string, error) {
			if !opts.ReadOnly {
				f.writable = append(f.writable, command)
			}
			cmd := exec.CommandContext(ctx, "sh", "-c", command)
			cmd.Dir = cwd
			var stdout, stderr strings.Builder
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			return stdout.String(), stderr.String(), err
		},
	}
	f.git("init", "-q", "-b", "main")
	f.write("outside.txt", "OUTSIDE\n")
	f.write("app/main.go", "package main\n")
	f.write("app/secret.txt", "TOPSECRET\n")
	f.write("app/private/key", "TOPSECRET\n")
	f.commit("first version")
	f.write("app/main.go", "package main\n\n// export totals\n")
	f.write("app/secret.txt", "TOPSECRET two\n")
	f.write("outside.txt", "OUTSIDE two\n")
	f.commit("Add totals")
	return f
}

func (f *gitFixture) git(args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=Ada", "-c", "user.email=ada@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = f.root
	output, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (f *gitFixture) write(name, content string) {
	f.t.Helper()
	path := filepath.Join(f.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *gitFixture) commit(message string) {
	f.t.Helper()
	f.git("add", "-A")
	f.git("commit", "-q", "-m", message)
}

func (f *gitFixture) call(args map[string]any) (string, error) {
	return f.registry.GitTool().Handler(context.Background(), makeToolCall(GitToolName, "git", args))
}

func TestGitToolReadsHistory(t *testing.T) {
	f := newGitFixture(t)
	f.write("app/main.go", "package main\n\n// export totals\n// draft\n")
	f.write("app/new.go", "package main\n")
	tests := []struct {
		name         string
		args         map[string]any
		want, reject string
	}{
		{"log", map[string]any{"action": "log"}, "Ada: Add totals", ""},
		{"log limit", map[string]any{"action": "log", "limit": 1}, "Add totals", "first version"},
		{"log range", map[string]any{"action": "log", "from": "HEAD~1", "to": "main"}, "Add totals", "first version"},
		{"log search", map[string]any{"action": "log", "search": "export totals"}, "Add totals", "first version"},
		{"log message", map[string]any{"action": "log", "message": "FIRST"}, "first version", "Add totals"},
		{"show", map[string]any{"action": "show", "revision": "HEAD"}, "+// export totals", ""},
		{"file", map[string]any{"action": "file", "revision": "HEAD~1", "path": "main.go"}, "package main", "totals"},
		{"file by absolute path", map[string]any{"action": "file", "revision": "HEAD", "path": filepath.Join(f.workspace, "main.go")}, "export totals", ""},
		{"diff of uncommitted work", map[string]any{"action": "diff"}, "+// draft", "+// export"},
		{"diff of two revisions", map[string]any{"action": "diff", "from": "HEAD~1", "to": "HEAD", "path": "main.go"}, "+// export totals", "draft"},
		{"blame", map[string]any{"action": "blame", "path": "main.go", "revision": "HEAD", "start_line": 3, "end_line": 3}, "// export totals", "package main"},
		{"status", map[string]any{"action": "status"}, "new.go", ""},
		{"no match", map[string]any{"action": "log", "message": "it's absent"}, "nothing matches", ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output, err := f.call(test.args)
			if err != nil || !strings.Contains(output, test.want) || (test.reject != "" && strings.Contains(output, test.reject)) {
				t.Fatalf("Git(%v) = %q, %v; want %q without %q", test.args, output, err, test.want, test.reject)
			}
		})
	}
	if len(f.writable) > 0 {
		t.Fatalf("commands ran outside the read-only sandbox: %q", f.writable)
	}
}

// The sandbox hides a file on disk, but git would still print its committed
// content from the object store.
func TestGitToolKeepsHiddenAndOutsideFilesOut(t *testing.T) {
	f := newGitFixture(t)
	f.write("app/secret.txt", "TOPSECRET three\n")
	blob := f.git("rev-parse", "HEAD:app/secret.txt")
	tree := f.git("rev-parse", "HEAD:app")
	for _, args := range []map[string]any{
		{"action": "log"},
		{"action": "log", "search": "TOPSECRET"},
		{"action": "log", "path": "secret.txt"},
		{"action": "show", "revision": "HEAD"},
		{"action": "show", "revision": "HEAD~1"},
		{"action": "show", "revision": "HEAD", "path": "SECRET.txt"},
		{"action": "show", "revision": blob},
		{"action": "show", "revision": tree},
		{"action": "show", "revision": "HEAD:app/secret.txt"},
		{"action": "file", "revision": "HEAD", "path": "secret.txt"},
		{"action": "file", "revision": "HEAD", "path": "./private/../secret.txt"},
		{"action": "file", "revision": "HEAD", "path": "private/key"},
		{"action": "file", "revision": "HEAD", "path": "../outside.txt"},
		{"action": "file", "revision": "HEAD", "path": "."},
		{"action": "diff"},
		{"action": "diff", "from": "HEAD~1", "to": "HEAD"},
		{"action": "diff", "from": "HEAD~1", "path": "private"},
		{"action": "blame", "path": "secret.txt"},
		{"action": "blame", "path": "../outside.txt"},
		{"action": "status"},
	} {
		output, err := f.call(args)
		text := output
		if err != nil {
			text += err.Error()
		}
		if strings.Contains(text, "TOPSECRET") || strings.Contains(text, "OUTSIDE") || strings.Contains(output, "secret.txt") {
			t.Errorf("Git(%v) leaked: %q, %v", args, output, err)
		}
		if args["search"] == "TOPSECRET" && !strings.Contains(output, "nothing matches") {
			t.Errorf("search found a hidden file: %q", output)
		}
	}
}

func TestGitToolTakesNoOptionsOrCommands(t *testing.T) {
	f := newGitFixture(t)
	marker := filepath.Join(f.root, "marker")
	f.write("app/.gitattributes", "*.go diff=evil\n")
	f.git("config", "diff.evil.textconv", "touch "+marker+"; cat")
	f.git("config", "diff.evil.command", "touch "+marker+"; true")
	f.git("config", "core.fsmonitor", "touch "+marker+"; false")
	f.write("app/main.go", "package changed\n")
	for _, args := range []map[string]any{
		{"action": "show", "revision": "--output=" + marker},
		{"action": "show", "revision": "HEAD'; touch " + marker + "; '"},
		{"action": "log", "from": "--output=" + marker},
		{"action": "log", "to": "HEAD~1..HEAD"},
		{"action": "file", "revision": "", "path": "main.go"},
		{"action": "push"},
	} {
		if output, err := f.call(args); err == nil {
			t.Errorf("Git(%v) was accepted: %q", args, output)
		}
	}
	for _, args := range []map[string]any{
		{"action": "log", "search": "'; touch " + marker + "; '"},
		{"action": "log", "message": "$(touch " + marker + ")"},
		{"action": "log", "path": "--output=" + marker},
		{"action": "log", "search": "totals"},
		{"action": "show", "revision": "HEAD"},
		{"action": "diff"},
		{"action": "blame", "path": "main.go"},
		{"action": "status"},
	} {
		if _, err := f.call(args); err != nil {
			t.Errorf("Git(%v): %v", args, err)
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("a model argument or repository config ran a program: %v", err)
	}
}

func TestGitToolCutsLongOutput(t *testing.T) {
	f := newGitFixture(t)
	f.write("app/big.txt", strings.Repeat("line of text\n", 10000))
	f.commit("big")
	output, err := f.call(map[string]any{"action": "show", "revision": "HEAD"})
	if err != nil || len(output) > gitMaxOutput+500 || !strings.Contains(output, "Narrow it with path") {
		t.Fatalf("output of %d bytes, %v", len(output), err)
	}
}
