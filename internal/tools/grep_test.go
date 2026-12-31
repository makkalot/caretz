package tools

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTruncateLine(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxChars int
		want     string
	}{
		{"short string unchanged", "short", 100, "short"},
		{"exactly at limit", "exactly10!", 10, "exactly10!"},
		{"over limit", strings.Repeat("x", 600), 500, strings.Repeat("x", 500) + "... [truncated]"},
		{"empty string", "", 100, ""},
		{"one char over", "abcde", 4, "abcd... [truncated]"},
		{"multibyte characters", "é日🙂!", 3, "é日🙂... [truncated]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateLine(tt.input, tt.maxChars)
			if got != tt.want {
				t.Errorf("TruncateLine(%d chars, max=%d) = %q, want %q",
					len(tt.input), tt.maxChars, got, tt.want)
			}
		})
	}
}

// Only caretz's own saved output is left out, not a project folder that happens
// to be called tool-output.
func TestGrepFallbackSkipsOnlyCaretzsSavedOutput(t *testing.T) {
	workspace := t.TempDir()
	for _, rel := range []string{"src/tool-output/a.txt", ".caretz/tool-output/cli/b.txt"} {
		path := filepath.Join(workspace, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	search := func(path string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", grepFallbackCommand(GrepToolArguments{Pattern: "needle"}, path, DefaultGrepLimit)).CombinedOutput()
		if err != nil {
			t.Fatalf("grep: %v\n%s", err, out)
		}
		return string(out)
	}
	if out := search(workspace); !strings.Contains(out, "a.txt") || strings.Contains(out, "b.txt") {
		t.Fatalf("searching the project found:\n%s\nwant only a.txt", out)
	}
	for _, path := range []string{".caretz", ".caretz/tool-output"} {
		if out := search(filepath.Join(workspace, path)); !strings.Contains(out, "b.txt") {
			t.Fatalf("searching %s found:\n%s\nwant b.txt", path, out)
		}
	}
}

func TestShelljoin(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"simple args", []string{"--flag", "value"}, "'--flag' 'value'"},
		{"arg with space", []string{"hello world"}, "'hello world'"},
		{"arg with single quote", []string{"it's"}, "'it'\\''s'"},
		{"arg with double quote", []string{`say "hi"`}, `'say "hi"'`},
		{"empty args", []string{}, ""},
		{"mixed", []string{"--flag", "hello world", "simple"}, "'--flag' 'hello world' 'simple'"},
		{"regex alternation", []string{"expense_extractor|expense_manager|expense_ocr"}, "'expense_extractor|expense_manager|expense_ocr'"},
		{"shell metacharacters", []string{"(foo); bar & baz $HOME `date`"}, "'(foo); bar & baz $HOME `date`'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Shelljoin(tt.args)
			if got != tt.want {
				t.Errorf("Shelljoin() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHandleGrepToolCall_QuotesRegexPattern(t *testing.T) {
	tmpDir := t.TempDir()
	resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(resolvedTmpDir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origCwd) }()

	var gotCommand string
	registry := &Registry{
		RunSandboxed: func(cwd, command string) (string, string, error) {
			gotCommand = command
			return "main.py:1:expense_extractor\n", "", nil
		},
	}

	toolCall := makeToolCall("Grep", "g-regex", map[string]any{
		"pattern": "expense_extractor|expense_manager|expense_ocr",
		"path":    "main.py",
	})

	if _, err := registry.HandleToolCall(toolCall); err != nil {
		t.Fatalf("HandleToolCall: %v", err)
	}

	wantPattern := "'expense_extractor|expense_manager|expense_ocr'"
	if !strings.Contains(gotCommand, wantPattern) {
		t.Fatalf("command %q does not contain quoted pattern %q", gotCommand, wantPattern)
	}
	if strings.Contains(gotCommand, "expense_extractor|expense_manager|expense_ocr ") {
		t.Fatalf("command exposes raw regex alternation to the shell: %q", gotCommand)
	}
}

func TestHandleGrepToolCall_UsesRipgrepWhenAvailable(t *testing.T) {
	tmpDir := t.TempDir()
	resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(resolvedTmpDir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origCwd) }()

	var grepCommand string
	registry := &Registry{
		RunSandboxed: func(cwd, command string) (string, string, error) {
			if command == "command -v 'rg'" {
				return "/usr/bin/rg\n", "", nil
			}
			grepCommand = command
			return "main.py:1:needle\n", "", nil
		},
	}

	toolCall := makeToolCall("Grep", "g-rg", map[string]any{
		"pattern": "needle",
		"path":    "main.py",
	})

	if _, err := registry.HandleToolCall(toolCall); err != nil {
		t.Fatalf("HandleToolCall: %v", err)
	}
	if !strings.HasPrefix(grepCommand, "rg ") {
		t.Fatalf("command = %q, want rg command", grepCommand)
	}
}

func TestHandleGrepToolCall_FallsBackToGrepWhenRipgrepMissing(t *testing.T) {
	tmpDir := t.TempDir()
	resolvedTmpDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	origCwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.Chdir(resolvedTmpDir); err != nil {
		t.Fatalf("Chdir: %v", err)
	}
	defer func() { _ = os.Chdir(origCwd) }()

	var grepCommand string
	registry := &Registry{
		RunSandboxed: func(cwd, command string) (string, string, error) {
			if command == "command -v 'rg'" {
				return "", "", errors.New("exit status 1")
			}
			grepCommand = command
			return "Makefile:1:needle\n", "", nil
		},
	}

	toolCall := makeToolCall("Grep", "g-fallback", map[string]any{
		"pattern": "needle",
		"path":    ".",
		"glob":    "Makefile",
	})

	if _, err := registry.HandleToolCall(toolCall); err != nil {
		t.Fatalf("HandleToolCall: %v", err)
	}
	if !strings.HasPrefix(grepCommand, "grep ") {
		t.Fatalf("command = %q, want grep fallback command", grepCommand)
	}
	if !strings.Contains(grepCommand, "'--include=Makefile'") {
		t.Fatalf("command = %q, want Makefile include glob", grepCommand)
	}
}

func TestGrepFallbackCommand_UsesExtendedRegex(t *testing.T) {
	command := grepFallbackCommand(GrepToolArguments{
		Pattern: `\$\{?[A-Z_]+\}?`,
	}, ".", 100)

	if !strings.Contains(command, "'-E'") {
		t.Fatalf("command = %q, want extended regex flag", command)
	}
	if strings.Contains(command, "'-F'") {
		t.Fatalf("command = %q, should not use fixed-string mode for regex search", command)
	}
}

func TestGrepFallbackCommand_LiteralUsesFixedStrings(t *testing.T) {
	command := grepFallbackCommand(GrepToolArguments{
		Pattern: `\$\{?[A-Z_]+\}?`,
		Literal: true,
	}, ".", 100)

	if !strings.Contains(command, "'-F'") {
		t.Fatalf("command = %q, want fixed-string flag", command)
	}
	if strings.Contains(command, "'-E'") {
		t.Fatalf("command = %q, should not use extended regex mode for literal search", command)
	}
}

func TestOnlyUnreadablePaths(t *testing.T) {
	tests := []struct {
		stderr string
		want   bool
	}{
		{"rg: /w/secrets: Operation not permitted (os error 1)\n", true},
		{"grep: /w/secrets/api.key: Permission denied\ngrep: /w/secrets/b: Permission denied\n", true},
		{"rg: /w/secrets: Operation not permitted (os error 1)\nrg: regex parse error\n", false},
		{"rg: regex parse error\n", false},
		{"", false},
	}
	for _, tt := range tests {
		if got := onlyUnreadablePaths(tt.stderr); got != tt.want {
			t.Errorf("onlyUnreadablePaths(%q) = %v, want %v", tt.stderr, got, tt.want)
		}
	}
}

func TestShellquote(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"simple string", "hello", "'hello'"},
		{"string with spaces", "hello world", "'hello world'"},
		{"string with single quote", "it's", "'it'\\''s'"},
		{"empty string", "", "''"},
		{"glob pattern", "*.go", "'*.go'"},
		{"path with spaces", "/path/to my/file", "'/path/to my/file'"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Shellquote(tt.input)
			if got != tt.want {
				t.Errorf("Shellquote(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}
