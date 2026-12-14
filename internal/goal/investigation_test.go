package goal

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

// What the planner had investigated stays in the goal, and its cost is
// charged, whether it returns a plan or stops to ask the user.
func TestPlannerInvestigationsAreRecordedWithPlansAndQuestions(t *testing.T) {
	asked := Investigation{Question: "which python?", Answer: "3.13 from the Makefile", Model: "small"}
	question := Proposal{NeedsHuman: true, Question: "upgrade or pin?", Tokens: 40, Investigations: []Investigation{asked}}
	plan := onePlan("check-1")
	plan.Tokens, plan.Investigations = 60, []Investigation{{Question: "does make test pass?", Answer: "yes"}}
	roles := &fakeRoles{plans: []Proposal{question, plan}}
	engine, store, _ := newTestEngine(roles, &fakeExec{})
	state, err := engine.Step(context.Background(), start(false))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingInput || state.TokensUsed != 40 {
		t.Fatalf("after the question: stage %s, tokens %d", state.Stage, state.TokensUsed)
	}
	if state, err = engine.Step(context.Background(), Answer{Text: "pin"}); err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingApproval || state.TokensUsed != 100 {
		t.Fatalf("after the plan: stage %s, tokens %d", state.Stage, state.TokensUsed)
	}
	entries := state.Entries(EntryInvestigation, 0)
	want := []string{"Q: which python? → 3.13 from the Makefile", "Q: does make test pass? → yes"}
	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("investigations = %q, want %q", entries, want)
	}
	if view := RenderMarkdown(state, DefaultLimits, engine.Now()); !strings.Contains(view, "# Investigations\n- Q: which python?") {
		t.Fatalf("state view lacks investigations:\n%s", view)
	}
	replayed, _, err := Replay(store.events)
	if err != nil || !reflect.DeepEqual(replayed, state) {
		t.Fatalf("replay differs: %v", err)
	}
}
