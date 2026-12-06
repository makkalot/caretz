package goal

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

var (
	passedCheck = CheckOutcome{Status: CheckPassed, Reason: "exit 0"}
	failedCheck = CheckOutcome{Status: CheckFailed, Reason: "exit 1: FAIL", Tail: "--- FAIL: TestJSON"}
)

// baselinePlan has a test of new behavior (E1, expect fail) and a build
// guard (E2, expect pass).
func baselinePlan() Proposal {
	plan := onePlan("check-1")
	plan.Evidence = []EvidenceItem{
		{ID: "E1", Check: Check{Argv: []string{"go", "test", "-run", "TestJSON"}}, Status: "valid", Expect: ExpectFail},
		{ID: "E2", Check: Check{Argv: []string{"go", "build"}}, Status: "valid", Expect: ExpectPass},
	}
	return plan
}

func TestBaselineAsExpectedRunsOnceAndReachesTheJudge(t *testing.T) {
	plan := baselinePlan()
	test := plan.Evidence[0].Check.Key()
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{test: {failedCheck, passedCheck}}}
	roles := &fakeRoles{plans: []Proposal{plan}, verdicts: []Verdict{done}}
	engine, store, _ := newTestEngine(roles, exec)
	var checks string
	engine.Roles = &recordingJudge{fakeRoles: roles, checks: &checks}
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || state.Stage != Done {
		t.Fatalf("stage %s, %v: %s", state.Stage, err, state.Question)
	}
	if got := state.Evidence.Items[0].Baseline; got == nil || got.Status != CheckFailed || got.Tail != failedCheck.Tail {
		t.Fatalf("E1 baseline = %+v", got)
	}
	if got := state.Evidence.Items[1].Baseline; got == nil || got.Status != CheckPassed {
		t.Fatalf("E2 baseline = %+v", got)
	}
	if !strings.Contains(checks, "before the work: failed (expected to fail)") {
		t.Fatalf("judge cannot see that E1 went from failing to passing:\n%s", checks)
	}
	if count := strings.Count(strings.Join(store.types(), " "), EventBaselineChecked); count != 1 {
		t.Fatalf("baseline recorded %d times", count)
	}
	replayed, _, err := Replay(store.events)
	if err != nil || !reflect.DeepEqual(replayed, state) {
		t.Fatalf("replay = %+v, %v", replayed, err)
	}
}

// recordingJudge keeps the check details the judge decided from.
type recordingJudge struct {
	*fakeRoles
	checks *string
}

func (r *recordingJudge) Judge(ctx context.Context, state State, checks string, review Review) (Verdict, error) {
	*r.checks = checks
	return r.fakeRoles.Judge(ctx, state, checks, review)
}

func TestBaselineMismatchPausesBeforeAnyWork(t *testing.T) {
	// E1 should fail but passes (the default); E2 should pass but fails.
	plan := baselinePlan()
	build := plan.Evidence[1].Check.Key()
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{build: {{Status: CheckFailed, Reason: "exit 1: undefined: Foo", Tail: "main.go:3: undefined: Foo"}}}}
	roles := &fakeRoles{plans: []Proposal{plan}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingInput || state.PausedFrom != Working || roles.workers != 0 {
		t.Fatalf("stage %s from %s, workers %d", state.Stage, state.PausedFrom, roles.workers)
	}
	for _, want := range []string{
		"E1 `go test -run TestJSON`: already passes before any work, so it cannot show the goal was done",
		"E2 `go build`: should pass before the work but already fails",
		"main.go:3: undefined: Foo",
		"/goal:evidence --edit",
	} {
		if !strings.Contains(state.Question, want) {
			t.Fatalf("question lacks %q:\n%s", want, state.Question)
		}
	}
	// Continuing keeps the recorded baseline: the work runs without asking again.
	state, err = engine.Step(context.Background(), Answer{Text: "continue"})
	if err != nil || state.Stage != Done || roles.workers != 1 {
		t.Fatalf("after continue: stage %s, workers %d, %v: %s", state.Stage, roles.workers, err, state.Question)
	}
}

func TestBlockedBaselineRerunsAfterTheAnswer(t *testing.T) {
	plan := baselinePlan()
	test := plan.Evidence[0].Check.Key()
	blocked := CheckOutcome{Status: CheckEnvBlocked, Reason: "sandbox denied network", Tail: "dial tcp: operation not permitted"}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{test: {blocked, failedCheck, passedCheck}}}
	roles := &fakeRoles{plans: []Proposal{plan}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || state.Stage != AwaitingInput || len(state.Blocked) != 1 || state.Evidence.Items[0].Baseline != nil {
		t.Fatalf("blocked baseline: stage %s, blocked %+v, E1 %+v, %v", state.Stage, state.Blocked, state.Evidence.Items[0].Baseline, err)
	}
	if !strings.Contains(state.Question, "dial tcp: operation not permitted") {
		t.Fatalf("question hides the output:\n%s", state.Question)
	}
	state, err = engine.Step(context.Background(), Answer{Text: "granted"})
	if err != nil || state.Stage != Done || state.Evidence.Items[0].Baseline.Status != CheckFailed {
		t.Fatalf("after grant: stage %s, E1 %+v, %v", state.Stage, state.Evidence.Items[0].Baseline, err)
	}
}

// Evidence a check task writes must fail when that task finishes: a test of
// new behavior that already passes does not test it, so the check task
// retries with that reason.
func TestCheckTaskEvidenceThatAlreadyPassesRetriesTheCheckTask(t *testing.T) {
	script := Check{Argv: []string{"./verify.sh"}, WrittenBy: "tests"}
	plan := Proposal{
		PlanSummary:  "test first, then build",
		GoalCriteria: []string{"works"},
		Evidence:     []EvidenceItem{{ID: "E1", Check: script, Status: "missing", Expect: ExpectFail}},
		Ops: []PlanOp{
			{Op: OpAdd, Ref: "tests", Kind: KindCheck, Title: "write verify.sh", NextAction: "write", Validation: []string{"exists"}, Check: &Check{Argv: []string{"test", "-e", "verify.sh"}}},
			{Op: OpAdd, Ref: "build", Kind: KindWork, Title: "build", NextAction: "build", Validation: []string{"verified"}, Check: &script},
		},
	}
	// First draft of the test passes on the unchanged product; the second fails.
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{script.Key(): {passedCheck, failedCheck}}}
	roles := &fakeRoles{plans: []Proposal{plan}, verdicts: []Verdict{done}}
	engine, store, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || state.Stage != Done {
		t.Fatalf("stage %s, %v: %s", state.Stage, err, state.Question)
	}
	tests := state.Tasks[0]
	if tests.Attempts != 2 || len(tests.CheckHistory) != 2 || tests.CheckHistory[0].Passed || !strings.Contains(tests.CheckHistory[0].Reason, "evidence E1 `./verify.sh` written by this task already passes before any work") {
		t.Fatalf("check task history = %+v", tests.CheckHistory)
	}
	if baseline := state.Evidence.Items[0].Baseline; baseline == nil || baseline.Status != CheckFailed {
		t.Fatalf("E1 baseline = %+v", baseline)
	}
	if Contains(store.types(), EventBaselineChecked) {
		t.Fatal("evidence a check task writes ran before that task")
	}
}

// Once a worker has changed the product, a baseline no longer shows the state
// before the work, so new evidence from a revision does not get one.
func TestNoBaselineAfterWorkStarted(t *testing.T) {
	state := State{
		Evidence: Evidence{Items: []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"go", "test"}}}}},
		Tasks:    []Task{{ID: "T1", Kind: KindCheck, Attempts: 1}},
	}
	if due := state.baselineDue(); len(due) != 1 {
		t.Fatalf("a check task does not change the product: due %+v", due)
	}
	state.Tasks = append(state.Tasks, Task{ID: "T2", Attempts: 1})
	if due := state.baselineDue(); len(due) != 0 {
		t.Fatalf("baseline due after work started: %+v", due)
	}
}
