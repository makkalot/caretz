package memory

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/makkalot/caretz/lib/llm"
	libmemory "github.com/makkalot/caretz/lib/memory"
	"github.com/makkalot/caretz/lib/memory/files"
)

func TestToolSearchReadsCurrentMemory(t *testing.T) {
	ctx := context.Background()
	store := files.New(files.Options{
		Root:       t.TempDir(),
		PerProject: true,
		Now:        func() time.Time { return time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC) },
	})
	session := &planSession{}
	integration, err := NewIntegration(store, libmemory.Scope{Project: "p"}, IntegrationOptions{})(session)
	if err != nil {
		t.Fatal(err)
	}
	tool := integration.Tools()[0]
	properties := tool.Definition.Parameters["properties"].(map[string]any)
	actions := properties["action"].(map[string]any)["enum"].([]string)
	if want := []string{"add", "replace", "remove", "search"}; !slices.Equal(actions, want) {
		t.Fatalf("actions = %v, want %v", actions, want)
	}
	call := func(args string) (string, error) {
		return tool.Handler(ctx, llm.ToolCall{Name: ToolName, Arguments: args})
	}
	for _, args := range []string{
		`{"action":"add","target":"project","section":"Gotchas","text":"CUDA needs a driver update."}`,
		`{"action":"add","target":"project","section":"Facts","text":"Run make test."}`,
		`{"action":"add","target":"project","section":"Decisions","text":"Use 2026-12-24 as the fixture date."}`,
		`{"action":"add","target":"user","text":"Prefers CUDA examples."}`,
		`{"action":"replace","target":"project","match":"needs a driver update","text":"CUDA now\nworks."}`,
	} {
		if _, err := call(args); err != nil {
			t.Fatal(err)
		}
	}
	session.plan = true
	out, err := call(`{"action":"search","target":"project","text":"cUdA"}`)
	if err != nil || !strings.HasPrefix(out, "## Gotchas\n- CUDA now\n  works.") || strings.Contains(out, "Facts") {
		t.Fatalf("project search = %q, %v", out, err)
	}
	out, err = call(`{"action":"search","target":"project","text":"now WORKS"}`)
	if err != nil || !strings.HasPrefix(out, "## Gotchas\n- CUDA now\n  works.") {
		t.Fatalf("wrapped search = %q, %v", out, err)
	}
	out, err = call(`{"action":"search","target":"project","text":"- CUDA now\n  works. (2026-12-24)"}`)
	if err != nil || out != "## Gotchas\n- CUDA now\n  works. (2026-12-24)" {
		t.Fatalf("search for copied entry = %q, %v", out, err)
	}
	out, err = call(`{"action":"search","target":"user","text":"cuda"}`)
	if err != nil || !strings.HasPrefix(out, "- Prefers CUDA examples.") || strings.Contains(out, "\n") {
		t.Fatalf("user search = %q, %v", out, err)
	}
	out, err = call(`{"action":"search","target":"project","text":"driver update"}`)
	if err != nil || out != "No matching entries in project memory." {
		t.Fatalf("search for replaced text = %q, %v", out, err)
	}
	out, err = call(`{"action":"search","target":"project","text":"2026-12-24"}`)
	if err != nil || out != "## Decisions\n- Use 2026-12-24 as the fixture date. (2026-12-24)" {
		t.Fatalf("search for date in entry text only = %q, %v", out, err)
	}
	for _, tt := range []struct {
		args, want string
	}{
		{`{"action":"search","target":"project","text":" "}`, "memory search needs a non-empty query in text"},
		{`{"action":"search","target":"project","text":"-"}`, "letter or number"},
		{`{"action":"search","target":"project","text":"()"}`, "letter or number"},
		{`{"action":"search","target":"project","text":"(2026-12-24)"}`, "letter or number"},
		{`{"action":"search","target":"project","text":"- (2026-12-24)"}`, "letter or number"},
		{`{"action":"search","target":"all","text":"cuda"}`, "memory search target"},
		{`{"action":"list","target":"project"}`, "valid actions are add, replace, remove, search"},
	} {
		if _, err := call(tt.args); err == nil || !strings.Contains(err.Error(), tt.want) || errors.Is(err, libmemory.ErrRejected) {
			t.Fatalf("call %s = %v, want %q", tt.args, err, tt.want)
		}
	}
}

func TestMatchHintsCountTechnicalTermsAndIgnoreCommonWords(t *testing.T) {
	call := memoryTool(t, files.New(files.Options{Root: t.TempDir()}), libmemory.Scope{})
	for _, args := range []string{
		`{"action":"add","target":"project","section":"Facts","text":"The CI box has a GPU."}`,
		`{"action":"add","target":"project","section":"Decisions","text":"Update go.mod by hand."}`,
		`{"action":"add","target":"project","section":"Gotchas","text":"Sign in with a badge."}`,
		`{"action":"add","target":"project","section":"Gotchas","text":"Do not use the badge after midnight."}`,
	} {
		if _, err := call(args); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		args, want string
	}{
		{`{"action":"remove","target":"project","match":"CI has GPU"}`, "## Facts\n- The CI box has a GPU."},
		{`{"action":"remove","target":"project","match":"edit go.mod"}`, "## Decisions\n- Update go.mod by hand."},
		{`{"action":"remove","target":"project","match":"deploy with containers"}`, "no close entries found"},
		{`{"action":"remove","target":"project","match":"Do not use Kubernetes after deployment"}`, "no close entries found"},
	} {
		if _, err := call(tt.args); !errors.Is(err, libmemory.ErrRejected) || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("call %s = %v, want rejection with %q", tt.args, err, tt.want)
		}
	}
}

func TestMatchHintsLabelUnsectionedNotesAfterHeadings(t *testing.T) {
	call := memoryTool(t, files.New(files.Options{Root: t.TempDir()}), libmemory.Scope{})
	for _, args := range []string{
		`{"action":"add","target":"project","text":"GPU benchmarks run nightly."}`,
		`{"action":"add","target":"project","section":"Facts","text":"The CI box has a GPU."}`,
	} {
		if _, err := call(args); err != nil {
			t.Fatal(err)
		}
	}
	_, err := call(`{"action":"remove","target":"project","match":"CI has GPU"}`)
	if !errors.Is(err, libmemory.ErrRejected) {
		t.Fatalf("remove = %v, want rejection", err)
	}
	hints := err.Error()
	fact := strings.Index(hints, "## Facts\n- The CI box has a GPU.")
	unsectioned := strings.Index(hints, "## (no section)\n- GPU benchmarks run nightly.")
	if fact < 0 || unsectioned <= fact {
		t.Fatalf("expected ranked hints with separate headings, got %q", hints)
	}
}

func TestMatchRejectionsSuggestCurrentEntries(t *testing.T) {
	store := files.New(files.Options{Root: t.TempDir()})
	scope := libmemory.Scope{}
	call := memoryTool(t, store, scope)
	for _, args := range []string{
		`{"action":"add","target":"project","section":"Facts","text":"CUDA is available."}`,
		`{"action":"add","target":"project","section":"Gotchas","text":"CUDA driver needs a restart."}`,
		`{"action":"add","target":"project","section":"Decisions","text":"CUDA is the default backend."}`,
		`{"action":"add","target":"project","section":"In progress","text":"CUDA benchmarks are pending."}`,
	} {
		if _, err := call(args); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		args string
		want []string
	}{
		{
			`{"action":"replace","target":"project","match":"cuda driver needs updating","text":"New note."}`,
			[]string{"no entry", "Closest current entries:\n## Gotchas\n- CUDA driver needs a restart."},
		},
		{
			`{"action":"remove","target":"project","match":"CUDA"}`,
			[]string{"4 entries", "## Facts\n- CUDA is available.", "## Gotchas\n- CUDA driver needs a restart.", "## Decisions\n- CUDA is the default backend."},
		},
		{
			`{"action":"remove","target":"project","match":"unrelated"}`,
			[]string{"no close entries found"},
		},
	} {
		_, err := call(tt.args)
		if !errors.Is(err, libmemory.ErrRejected) {
			t.Fatalf("call %s = %v, want rejection", tt.args, err)
		}
		for _, want := range tt.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q lacks %q", err, want)
			}
		}
		if strings.Contains(err.Error(), "## In progress") {
			t.Errorf("error exceeds the hint cap: %v", err)
		}
	}

	r := reviewer{store: store, scope: scope}
	record := Reviewed{}
	rejected, err := r.applyReply(context.Background(), `{"ops":[{"action":"remove","target":"project","match":"cuda driver needs updating"}]}`, &record)
	if err != nil || len(rejected) != 1 || !strings.Contains(rejected[0], "## Gotchas\n- CUDA driver needs a restart.") {
		t.Fatalf("review rejections = %v, err = %v", rejected, err)
	}
	out, err := call(`{"action":"search","target":"project","text":"CUDA"}`)
	if err != nil || strings.Count(out, "CUDA") != 4 {
		t.Fatalf("search after rejected edits = %q, %v", out, err)
	}
}
