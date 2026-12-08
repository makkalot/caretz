package tools

import (
	"context"
	"testing"

	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/lib/llm"
)

// A coordinator session is read-only and can't see Edit, while the registry
// its subagents start from is writable and has every tool.
func TestForSubagentAppliesSubagentTools(t *testing.T) {
	var got sandbox.RunOptions
	build := false
	session := (&Registry{
		DisabledTools: map[string]bool{"Edit": true, "Write": true},
		RunSandboxedOptions: func(_ context.Context, _, _ string, opts sandbox.RunOptions) (string, string, error) {
			got = opts
			return "ok", "", nil
		},
	}).WithPlanMode(true).WithSubagentTools(SubagentTools{DisabledTools: map[string]bool{"WebFetch": true}, PlanMode: &build})

	if !session.PlanModeLocked() || session.IsToolEnabled("Edit") {
		t.Fatalf("session: locked=%v edit=%v", session.PlanModeLocked(), session.IsToolEnabled("Edit"))
	}
	// Clones of the session's registry keep its policy.
	if !session.WithWorkspaceDir(t.TempDir()).PlanModeLocked() {
		t.Fatal("a clone of the session's registry lost its subagent tools")
	}

	child := session.ForSubagent()
	if child.PlanMode() || child.PlanModeLocked() {
		t.Fatalf("child: plan=%v locked=%v, want build mode and unlocked", child.PlanMode(), child.PlanModeLocked())
	}
	if !child.IsToolEnabled("Edit") || !child.IsToolEnabled("Write") || child.IsToolEnabled("WebFetch") {
		t.Fatalf("child tools: edit=%v write=%v webfetch=%v", child.IsToolEnabled("Edit"), child.IsToolEnabled("Write"), child.IsToolEnabled("WebFetch"))
	}
	if _, err := child.HandleToolCall(llm.ToolCall{ID: "1", Name: "Bash", Arguments: `{"command":"make"}`}); err != nil || got.ReadOnly {
		t.Fatalf("child Bash err=%v readOnly=%v, want writable", err, got.ReadOnly)
	}
	if _, err := session.HandleToolCall(llm.ToolCall{ID: "2", Name: "Bash", Arguments: `{"command":"ls"}`}); err != nil || !got.ReadOnly {
		t.Fatalf("session Bash err=%v readOnly=%v, want read-only", err, got.ReadOnly)
	}
	// A grandchild registry has no policy left to apply.
	if grandchild := child.ForSubagent(); grandchild.PlanMode() || !grandchild.IsToolEnabled("Edit") {
		t.Fatal("ForSubagent of a subagent registry changed it")
	}
}

// Without a fixed mode the subagents follow the session's live mode, as
// they do without a policy.
func TestForSubagentFollowsSessionModeWhenNotFixed(t *testing.T) {
	session := (&Registry{}).WithSubagentTools(SubagentTools{})
	if session.PlanModeLocked() {
		t.Fatal("a policy without a mode must not lock the session's mode")
	}
	session.SetPlanMode(true)
	if !session.ForSubagent().PlanMode() {
		t.Fatal("subagent did not follow the session into plan mode")
	}
	if plain := (&Registry{}).WithPlanMode(true).ForSubagent(); !plain.PlanMode() {
		t.Fatal("ForSubagent without a policy must keep the session's mode")
	}
}
