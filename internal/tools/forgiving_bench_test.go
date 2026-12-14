package tools

// Benchmarks for the forgiving tool-call handling, each well-formed case
// next to the strict implementation it replaced, plus the cost of the error
// paths that now do extra work (edit hints, path suggestions).
//
//	go test ./internal/tools -run '^$' -bench 'ParseToolArgs|ResolveToolName|EditMiss|ReadMissing' -benchmem

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/makkalot/caretz/lib/llm"
)

// legacyParseToolArgs is parseToolArgs before coercion was added.
func legacyParseToolArgs(toolCall llm.ToolCall, target any) error {
	return json.Unmarshal([]byte(toolCall.Arguments), target)
}

func BenchmarkParseToolArgs(b *testing.B) {
	cases := []struct {
		name   string
		args   string
		target func() any
	}{
		{"read", `{"file_path":"internal/tools/read.go","offset":100,"limit":50}`, func() any { return &ReadToolArguments{} }},
		{"grep", `{"pattern":"func .*Handle","path":"internal","glob":"*.go","ignore_case":true,"context":2}`, func() any { return &GrepToolArguments{} }},
		{"edit", `{"file_path":"a.go","edits":[{"old_string":"return process(ctx, req, 250)","new_string":"return processV2(ctx, req, 250)"},{"old_string":"func a() {}","new_string":"func b() {}"}]}`, func() any { return &MultiEditToolArguments{} }},
	}
	for _, c := range cases {
		call := llm.ToolCall{Arguments: c.args}
		b.Run(c.name+"/legacy", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := legacyParseToolArgs(call, c.target()); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(c.name+"/new", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := parseToolArgs(call, c.target()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}

	// Calls the legacy decoder rejected outright; these take the slow path.
	coerced := []struct {
		name   string
		args   string
		target func() any
	}{
		{"read-string-numbers", `{"file_path":"internal/tools/read.go","offset":"100","limit":"50"}`, func() any { return &ReadToolArguments{} }},
		{"grep-string-bool", `{"pattern":"func .*Handle","path":"internal","ignore_case":"true","context":"2"}`, func() any { return &GrepToolArguments{} }},
		{"edit-stringified-array", `{"file_path":"a.go","edits":"[{\"old_string\":\"return process(ctx, req, 250)\",\"new_string\":\"return processV2(ctx, req, 250)\"}]"}`, func() any { return &MultiEditToolArguments{} }},
		{"edit-single-object", `{"file_path":"a.go","edits":{"old_string":"return process(ctx, req, 250)","new_string":"return processV2(ctx, req, 250)"}}`, func() any { return &MultiEditToolArguments{} }},
	}
	for _, c := range coerced {
		call := llm.ToolCall{Arguments: c.args}
		b.Run("coerced/"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := parseToolArgs(call, c.target()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("field-error/read", func(b *testing.B) {
		call := llm.ToolCall{Arguments: `{"file_path":"a.go","offset":"ten","limit":"lots"}`}
		b.ReportAllocs()
		for b.Loop() {
			if err := parseToolArgs(call, &ReadToolArguments{}); err == nil {
				b.Fatal("expected error")
			}
		}
	})
}

func BenchmarkResolveToolName(b *testing.B) {
	registry := &Registry{}
	noop := func(context.Context, llm.ToolCall) (string, error) { return "", nil }
	for i := 0; i < 20; i++ {
		if err := registry.RegisterTool(Tool{Definition: llm.ToolDefinition{Name: fmt.Sprintf("custom_tool_%d", i)}, Handler: noop}); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("legacy-exact", func(b *testing.B) {
		for b.Loop() {
			_ = isBuiltInToolName("Bash")
		}
	})
	for _, name := range []string{"Bash", "custom_tool_7", "bash", "web_search", "Frobnicate"} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_, _ = registry.ResolveToolName(name)
			}
		})
	}
}

func BenchmarkEditMiss(b *testing.B) {
	for _, lines := range []int{200, 2000, 20000} {
		content := benchSourceFile(lines)
		target := lines * 3 / 4
		// A near miss: the model misremembered one line of a three-line block.
		edits := []EditEntry{{
			OldText: fmt.Sprintf("func handler%d(ctx context.Context, req *Request) (*Response, error) { return process(ctx, req, %d) }\nfunc handler%d(ctx context.Context, req *Req) (*Response, error) { return proc(ctx, req) }\nfunc handler%d(ctx context.Context, req *Request) (*Response, error) { return process(ctx, req, %d) }", target, target, target+1, target+2, target+2),
			NewText: "x",
		}}
		b.Run(fmt.Sprintf("lines=%d", lines), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ApplyEdits(content, edits); err == nil {
					b.Fatal("expected miss")
				}
			}
		})
	}
}

func BenchmarkReadMissing(b *testing.B) {
	for _, files := range []int{100, 5000} {
		b.Run(fmt.Sprintf("files=%d", files), func(b *testing.B) {
			registry, dir := benchWorkspace(b)
			for i := 0; i < files; i++ {
				path := filepath.Join(dir, fmt.Sprintf("pkg%d", i%50), fmt.Sprintf("file_%d.go", i))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					b.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
			}
			call := makeToolCall("Read", "r", map[string]any{"file_path": "pkg3/fiel_103.go"})
			b.ReportAllocs()
			for b.Loop() {
				if _, err := registry.HandleToolCall(call); err == nil {
					b.Fatal("expected error")
				}
			}
		})
	}
}
