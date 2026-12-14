package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/lib/llm"
)

func workspaceRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return (&Registry{}).WithWorkspaceDir(dir), dir
}

func writeWorkspaceFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuiltInToolNamesMatchIsBuiltInToolName(t *testing.T) {
	for _, name := range builtInToolNames {
		if !isBuiltInToolName(name) {
			t.Errorf("builtInToolNames has %q, which isBuiltInToolName rejects", name)
		}
	}
}

func TestResolveToolName(t *testing.T) {
	noop := func(context.Context, llm.ToolCall) (string, error) { return "", nil }
	registry := &Registry{}
	for _, name := range []string{"DeployPreview", "deploy_preview_v2", "Lint", "lint_"} {
		if err := registry.RegisterTool(Tool{Definition: llm.ToolDefinition{Name: name}, Handler: noop}); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name   string
		want   string
		wantOK bool
	}{
		{"Bash", "Bash", true},
		{"bash", "Bash", true},
		{"BASH", "Bash", true},
		{" read ", "Read", true},
		{"web_search", "WebSearch", true},
		{"Web-Fetch", "WebFetch", true},
		{"update_tasks", "UpdateTasks", true},
		{"ls", "Ls", true},
		{"deploy-preview", "DeployPreview", true},
		{"DeployPreviewV2", "deploy_preview_v2", true},
		{"deploy_preview_v2", "deploy_preview_v2", true},
		// "Lint" and "lint_" fold to the same key, so a third spelling is ambiguous.
		{"LINT", "LINT", false},
		{"Lint", "Lint", true},
		{"read_file", "read_file", false},
		{"", "", false},
		{"Nope", "Nope", false},
	}
	for _, tt := range tests {
		got, ok := registry.ResolveToolName(tt.name)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("ResolveToolName(%q) = %q, %v; want %q, %v", tt.name, got, ok, tt.want, tt.wantOK)
		}
	}
	var nilRegistry *Registry
	if got, ok := nilRegistry.ResolveToolName("grep"); got != "Grep" || !ok {
		t.Errorf("nil registry ResolveToolName(grep) = %q, %v", got, ok)
	}
}

func TestHandleToolCallAcceptsLowercaseName(t *testing.T) {
	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "a.txt", "hello\n")
	msg, err := registry.HandleToolCall(makeToolCall("read", "r1", map[string]any{"file_path": "a.txt"}))
	if err != nil {
		t.Fatalf("read via lowercase name failed: %v", err)
	}
	if !strings.Contains(msg.Content, "1: hello") || msg.ToolCallID != "r1" {
		t.Fatalf("unexpected result %+v", msg)
	}
}

func TestHandleToolCallLowercaseNameStillHonorsDisabledTools(t *testing.T) {
	registry, _ := workspaceRegistry(t)
	registry = registry.WithDisabledTools(map[string]bool{"Bash": true})
	_, err := registry.HandleToolCall(makeToolCall("bash", "b1", map[string]any{"command": "echo hi"}))
	if err == nil || !strings.Contains(err.Error(), "tool Bash is disabled") {
		t.Fatalf("expected disabled error for lowercase bash, got %v", err)
	}
}

func TestUnavailableToolError(t *testing.T) {
	registry := (&Registry{}).WithDisabledTools(map[string]bool{"Bash": true})
	defs := []llm.ToolDefinition{{Name: "Read"}, {Name: "Grep"}}
	if err := registry.UnavailableToolError("Bash", defs); err.Error() != "tool Bash is disabled" {
		t.Errorf("disabled tool: got %v", err)
	}
	if err := registry.UnavailableToolError("Frobnicate", defs); err.Error() != `unknown tool "Frobnicate"; available tools: Read, Grep` {
		t.Errorf("unknown tool: got %v", err)
	}
}

func TestParseToolArgsStrictPathUnchanged(t *testing.T) {
	var args GrepToolArguments
	if err := parseToolArgs(llm.ToolCall{Arguments: `{"pattern":"x","context":2,"ignore_case":true}`}, &args); err != nil {
		t.Fatal(err)
	}
	if args.Pattern != "x" || args.Context != 2 || !args.IgnoreCase {
		t.Fatalf("got %+v", args)
	}
}

func TestParseToolArgsCoercesNearMisses(t *testing.T) {
	t.Run("numbers and bools as strings", func(t *testing.T) {
		var args GrepToolArguments
		err := parseToolArgs(llm.ToolCall{Arguments: `{"pattern":"x","context":"3","ignore_case":"true","literal":"no"}`}, &args)
		if err != nil {
			t.Fatal(err)
		}
		if args.Context != 3 || !args.IgnoreCase || args.Literal {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("integral float and pointer int", func(t *testing.T) {
		var args BashToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: `{"command":"ls","timeout_seconds":"30.0","background":0}`}, &args); err != nil {
			t.Fatal(err)
		}
		if args.TimeoutSeconds == nil || *args.TimeoutSeconds != 30 || args.Background {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("number and bool where a string is expected", func(t *testing.T) {
		var args GrepToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: `{"pattern":42,"glob":true}`}, &args); err != nil {
			t.Fatal(err)
		}
		if args.Pattern != "42" || args.Glob != "true" {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("array sent as a JSON string", func(t *testing.T) {
		var args MultiEditToolArguments
		err := parseToolArgs(llm.ToolCall{Arguments: `{"file_path":"a.go","edits":"[{\"old_string\":\"a\",\"new_string\":\"b\"}]"}`}, &args)
		if err != nil {
			t.Fatal(err)
		}
		if len(args.Edits) != 1 || args.Edits[0].OldText != "a" || args.Edits[0].NewText != "b" {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("single object where an array is expected", func(t *testing.T) {
		var args MultiEditToolArguments
		err := parseToolArgs(llm.ToolCall{Arguments: `{"file_path":"a.go","edits":{"old_string":"a","new_string":"b"}}`}, &args)
		if err != nil {
			t.Fatal(err)
		}
		if len(args.Edits) != 1 || args.Edits[0].OldText != "a" {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("single object sent as a JSON string", func(t *testing.T) {
		var args MultiEditToolArguments
		err := parseToolArgs(llm.ToolCall{Arguments: `{"file_path":"a.go","edits":"{\"old_string\":\"a\",\"new_string\":\"b\"}"}`}, &args)
		if err != nil {
			t.Fatal(err)
		}
		if len(args.Edits) != 1 || args.Edits[0].NewText != "b" {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("single string where a string array is expected", func(t *testing.T) {
		var args WebSearchToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: `{"query":"q","include_domains":"go.dev","max_results":"5"}`}, &args); err != nil {
			t.Fatal(err)
		}
		if len(args.IncludeDomains) != 1 || args.IncludeDomains[0] != "go.dev" || args.MaxResults != 5 {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("whole arguments double-encoded", func(t *testing.T) {
		var args ReadToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: `"{\"file_path\":\"a.go\",\"offset\":\"2\"}"`}, &args); err != nil {
			t.Fatal(err)
		}
		if args.FilePath != "a.go" || args.Offset != 2 {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("nested element fields", func(t *testing.T) {
		var args MultiEditToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: `{"file_path":"a.go","edits":[{"old_string":1,"new_string":2}]}`}, &args); err != nil {
			t.Fatal(err)
		}
		if args.Edits[0].OldText != "1" || args.Edits[0].NewText != "2" {
			t.Fatalf("got %+v", args)
		}
	})
	t.Run("empty arguments", func(t *testing.T) {
		var args LsToolArguments
		if err := parseToolArgs(llm.ToolCall{Arguments: "  "}, &args); err != nil {
			t.Fatal(err)
		}
	})
}

func TestParseToolArgsReportsFieldsThatStillDoNotFit(t *testing.T) {
	tests := []struct {
		name      string
		target    any
		arguments string
		want      string
	}{
		{"word for a number", &ReadToolArguments{}, `{"file_path":"a","offset":"ten"}`, `offset: expected integer, got "ten"`},
		{"fraction for an integer", &ReadToolArguments{}, `{"file_path":"a","limit":2.5}`, `limit: expected integer, got 2.5`},
		{"word for a bool", &GrepToolArguments{}, `{"pattern":"a","literal":"maybe"}`, `literal: expected boolean, got "maybe"`},
		{"object for a string", &BashToolArguments{}, `{"command":{"run":"ls"}}`, `command: expected string, got {"run":"ls"}`},
		{"nested element", &MultiEditToolArguments{}, `{"file_path":"a","edits":[{"old_string":["x"],"new_string":"y"}]}`, `edits[0].old_string: expected string, got ["x"]`},
		{"string for an object array", &MultiEditToolArguments{}, `{"file_path":"a","edits":"replace a with b"}`, `edits: expected array of objects, got "replace a with b"`},
		{"not an object", &ReadToolArguments{}, `["a.go"]`, `arguments: expected object, got ["a.go"]`},
		{"invalid JSON", &ReadToolArguments{}, `{"file_path": a.go}`, `arguments are not valid JSON`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := parseToolArgs(llm.ToolCall{Arguments: tt.arguments}, tt.target)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want it to contain %q", err, tt.want)
			}
		})
	}
	t.Run("one line per field", func(t *testing.T) {
		err := parseToolArgs(llm.ToolCall{Arguments: `{"pattern":"a","context":"x","literal":"y"}`}, &GrepToolArguments{})
		if err == nil {
			t.Fatal("expected error")
		}
		want := "context: expected integer, got \"x\"\nliteral: expected boolean, got \"y\""
		if err.Error() != want {
			t.Fatalf("got %q, want %q", err.Error(), want)
		}
	})
	t.Run("long values are truncated", func(t *testing.T) {
		err := parseToolArgs(llm.ToolCall{Arguments: `{"file_path":"a","offset":"` + strings.Repeat("z", 200) + `"}`}, &ReadToolArguments{})
		if err == nil || len(err.Error()) > 100 || !strings.HasSuffix(err.Error(), "...") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestMissingArgumentNamesUnexpectedKeys(t *testing.T) {
	registry, _ := workspaceRegistry(t)
	_, err := registry.HandleToolCall(makeToolCall("Read", "r1", map[string]any{"path": "a.go"}))
	want := "file_path is required; unexpected arguments: path; this tool takes: file_path, offset, limit"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("got %v, want it to contain %q", err, want)
	}
	_, err = registry.HandleToolCall(makeToolCall("Grep", "g1", map[string]any{}))
	if err == nil || !strings.HasSuffix(err.Error(), "pattern is required") {
		t.Fatalf("no extra keys should leave the error as is, got %v", err)
	}
}

func TestEditMissShowsClosestLines(t *testing.T) {
	content := strings.Join([]string{
		"package main",
		"",
		"import \"fmt\"",
		"",
		"func greet(name string) string {",
		"\treturn fmt.Sprintf(\"Hello, %s!\", name)",
		"}",
		"",
		"func main() {",
		"\tfmt.Println(greet(\"world\"))",
		"}",
	}, "\n")
	_, err := ApplyEdits(content, []EditEntry{{
		OldText: "func greet(name string) string {\n\treturn fmt.Sprintf(\"Hi, %s!\", name)\n}",
		NewText: "x",
	}})
	if err == nil {
		t.Fatal("expected a miss")
	}
	msg := err.Error()
	for _, want := range []string{"edit 1: not found in file", "lines 5-7", "5: func greet(name string) string {", "6: \treturn fmt.Sprintf(\"Hello, %s!\", name)"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q should contain %q", msg, want)
		}
	}
}

func TestEditMissWithNothingSimilar(t *testing.T) {
	_, err := ApplyEdits("alpha\nbeta\n", []EditEntry{{OldText: "zzzz qqqq", NewText: "x"}})
	if err == nil || !strings.Contains(err.Error(), "no similar lines were found") {
		t.Fatalf("got %v", err)
	}
}

func TestEditMissDetectsAlreadyAppliedEdit(t *testing.T) {
	content := "a\nb\nconst limit = 20\nc\n"
	_, err := ApplyEdits(content, []EditEntry{{OldText: "const limit = 10", NewText: "const limit = 20"}})
	if err == nil || !strings.Contains(err.Error(), "already in the file at line 3; the edit seems to be applied already") {
		t.Fatalf("got %v", err)
	}
	// Whitespace differences still count as applied.
	_, err = ApplyEdits("x\nconst  limit = 20   \n", []EditEntry{{OldText: "const limit = 10", NewText: "const  limit = 20"}})
	if err == nil || !strings.Contains(err.Error(), "applied already") {
		t.Fatalf("got %v", err)
	}
}

func TestEditMissThroughToolKeepsFileUnchanged(t *testing.T) {
	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "main.go", "func a() {}\nfunc b() {}\n")
	_, err := registry.HandleToolCall(makeToolCall("edit", "e1", map[string]any{
		"file_path":  "main.go",
		"old_string": "func c() {}",
		"new_string": "x",
	}))
	if err == nil || !strings.Contains(err.Error(), "closest matches") {
		t.Fatalf("got %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "main.go"))
	if string(data) != "func a() {}\nfunc b() {}\n" {
		t.Fatalf("file changed: %q", data)
	}
}

func TestDiceSimilarity(t *testing.T) {
	a := similarityProfile("return  value", nil)
	b := similarityProfile("RETURN value", nil)
	if got := diceSimilarity(a, b); got != 1 {
		t.Errorf("case and whitespace runs should not matter, got %v", got)
	}
	if got := diceSimilarity(similarityProfile("abc", nil), similarityProfile("xyz", nil)); got != 0 {
		t.Errorf("disjoint lines should score 0, got %v", got)
	}
	if got := diceSimilarity(similarityProfile("}", nil), similarityProfile("}", nil)); got != 1 {
		t.Errorf("single-character lines should match, got %v", got)
	}
}

func TestReadMissingFileSuggestsSimilarPaths(t *testing.T) {
	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "internal/tools/read.go", "x")
	writeWorkspaceFile(t, dir, "internal/tools/raed_test.go", "x")
	writeWorkspaceFile(t, dir, "cmd/read.go", "x")
	writeWorkspaceFile(t, dir, "node_modules/pkg/read.go", "x")
	writeWorkspaceFile(t, dir, "docs/unrelated.md", "x")

	_, err := registry.HandleToolCall(makeToolCall("Read", "r1", map[string]any{"file_path": "internal/tool/read.go"}))
	if err == nil {
		t.Fatal("expected an error")
	}
	want := "file not found: internal/tool/read.go\ndid you mean:\n  internal/tools/read.go\n  cmd/read.go"
	if !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("got %q, want prefix %q", err.Error(), want)
	}
	if strings.Contains(err.Error(), "node_modules") || strings.Contains(err.Error(), "unrelated") {
		t.Fatalf("suggestions should skip node_modules and unrelated files: %q", err.Error())
	}

	_, err = registry.HandleToolCall(makeToolCall("Read", "r2", map[string]any{"file_path": "internal/tools/raed.go"}))
	if err == nil || !strings.Contains(err.Error(), "internal/tools/read.go") {
		t.Fatalf("expected a close-spelling suggestion, got %v", err)
	}

	_, err = registry.HandleToolCall(makeToolCall("Read", "r3", map[string]any{"file_path": "nothing_like_it.xyz"}))
	if err == nil || err.Error() != "file not found: nothing_like_it.xyz" {
		t.Fatalf("got %v", err)
	}
}

func TestReadSuggestionsSkipHiddenPaths(t *testing.T) {
	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "secret/config.yaml", "x")
	registry.HiddenPaths = []string{filepath.Join(dir, "secret")}
	_, err := registry.HandleToolCall(makeToolCall("Read", "r1", map[string]any{"file_path": "config.yaml"}))
	if err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatalf("hidden paths must not be suggested, got %v", err)
	}
}

func TestReadDirectoryPointsAtLs(t *testing.T) {
	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "pkg/a.go", "x")
	_, err := registry.HandleToolCall(makeToolCall("Read", "r1", map[string]any{"file_path": "pkg"}))
	if err == nil || !strings.Contains(err.Error(), "pkg is a directory; use Ls") {
		t.Fatalf("got %v", err)
	}
}

func TestReadNegativeOffsetReadsFromEnd(t *testing.T) {
	out := FormatReadOutput([]byte(makeLines(100)), "f.txt", -20, 0)
	if !strings.Contains(out, "[File: f.txt, lines 81-100 of 100 total]") || !strings.Contains(out, "100: line 100") || strings.Contains(out, "80: line 80") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	out = FormatReadOutput([]byte(makeLines(100)), "f.txt", -20, 5)
	if !strings.Contains(out, "lines 81-85 of 100") || !strings.Contains(out, "offset=86") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	out = FormatReadOutput([]byte(makeLines(5)), "f.txt", -50, 0)
	if !strings.Contains(out, "lines 1-5 of 5") {
		t.Fatalf("offset past the start should clamp to line 1:\n%s", out)
	}

	registry, dir := workspaceRegistry(t)
	writeWorkspaceFile(t, dir, "log.txt", makeLines(30))
	msg, err := registry.HandleToolCall(makeToolCall("Read", "r1", map[string]any{"file_path": "log.txt", "offset": "-3"}))
	if err != nil || !strings.Contains(msg.Content, "lines 28-30 of 30") {
		t.Fatalf("got %v %q", err, msg.Content)
	}
}
