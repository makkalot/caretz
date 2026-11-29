package tools

// Hot-path benchmarks for well-formed tool calls. They use only APIs that
// predate the forgiving tool-call handling, so the same file can be run
// against an older checkout and compared with benchstat:
//
//	go test ./internal/tools -run '^$' -bench 'ToolCall|ApplyEditsHit|FormatReadOutput' -count 10

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func benchWorkspace(b *testing.B) (*Registry, string) {
	b.Helper()
	dir, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	registry := (&Registry{
		RunSandboxed: func(cwd, command string) (string, string, error) {
			return "a.go:1:match\n", "", nil
		},
	}).WithWorkspaceDir(dir)
	return registry, dir
}

func benchSourceFile(lines int) string {
	var sb strings.Builder
	for i := 0; i < lines; i++ {
		_, _ = fmt.Fprintf(&sb, "func handler%d(ctx context.Context, req *Request) (*Response, error) { return process(ctx, req, %d) }\n", i, i)
	}
	return sb.String()
}

func BenchmarkToolCallRead(b *testing.B) {
	registry, dir := benchWorkspace(b)
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(benchSourceFile(500)), 0o644); err != nil {
		b.Fatal(err)
	}
	call := makeToolCall("Read", "r", map[string]any{"file_path": "a.go", "offset": 100, "limit": 50})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := registry.HandleToolCall(call); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkToolCallEdit(b *testing.B) {
	registry, dir := benchWorkspace(b)
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(benchSourceFile(500)), 0o644); err != nil {
		b.Fatal(err)
	}
	forward := makeToolCall("Edit", "e", map[string]any{"file_path": "a.go", "edits": []map[string]any{
		{"old_text": "return process(ctx, req, 250)", "new_text": "return processV2(ctx, req, 250)"},
	}})
	back := makeToolCall("Edit", "e", map[string]any{"file_path": "a.go", "edits": []map[string]any{
		{"old_text": "return processV2(ctx, req, 250)", "new_text": "return process(ctx, req, 250)"},
	}})
	b.ReportAllocs()
	i := 0
	for b.Loop() {
		call := forward
		if i%2 == 1 {
			call = back
		}
		i++
		if _, err := registry.HandleToolCall(call); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkToolCallGrep(b *testing.B) {
	registry, _ := benchWorkspace(b)
	call := makeToolCall("Grep", "g", map[string]any{"pattern": "handler", "path": ".", "glob": "*.go", "ignore_case": true, "context": 2})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := registry.HandleToolCall(call); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkApplyEditsHit(b *testing.B) {
	content := benchSourceFile(2000)
	b.Run("exact", func(b *testing.B) {
		edits := []EditEntry{{OldText: "return process(ctx, req, 1500)", NewText: "x"}}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ApplyEdits(content, edits); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("normalized", func(b *testing.B) {
		edits := []EditEntry{{OldText: "func handler1500(ctx context.Context, req *Request) (*Response, error) { return process(ctx, req, 1500) }   \n", NewText: "x"}}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ApplyEdits(content, edits); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkFormatReadOutput(b *testing.B) {
	content := []byte(benchSourceFile(2000))
	b.ReportAllocs()
	for b.Loop() {
		_ = FormatReadOutput(content, "a.go", 1000, 100)
	}
}
