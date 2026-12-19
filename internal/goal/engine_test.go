package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/tasks"
	"github.com/makkalot/caretz/lib/eventing"
)

type memoryStore struct {
	events []eventing.GoalEvent
	synced int
}

func (s *memoryStore) Load() ([]eventing.GoalEvent, error) { return s.events, nil }
func (s *memoryStore) Append(event eventing.GoalEvent) error {
	s.events = append(s.events, event)
	return nil
}
func (s *memoryStore) Sync(State) error { s.synced++; return nil }

func (s *memoryStore) types() []string {
	var types []string
	for _, event := range s.events {
		types = append(types, event.Type)
	}
	return types
}

// fakeExec passes every check unless outcomes names it.
type fakeExec struct {
	outcomes map[string][]CheckOutcome
	ran      []string
}

func (e *fakeExec) EvidenceFiles(Check) []string { return nil }
func (e *fakeExec) FileHash(string) string       { return "hash" }
func (e *fakeExec) ValidateCheck(context.Context, Check) error {
	return nil
}
func (e *fakeExec) RunCheck(_ context.Context, check Check) (CheckOutcome, error) {
	e.ran = append(e.ran, check.Key())
	if queue := e.outcomes[check.Key()]; len(queue) > 0 {
		e.outcomes[check.Key()] = queue[1:]
		return queue[0], nil
	}
	return CheckOutcome{Status: CheckPassed, Reason: "exit 0"}, nil
}

type fakeRoles struct {
	plans    []Proposal
	planErr  error
	verdicts []Verdict
	requests []PlanRequest
	workers  int
	// crashes is how many worker runs lose their model before one finishes.
	crashes int
	// review, when set, replaces the default review.
	review *Review
	// prove returns the proof of each finding; nil leaves every finding
	// unproven.
	prove  func(Finding) Proof
	proved [][]Finding
	judged []Review
}

func (r *fakeRoles) Prove(_ context.Context, _ State, findings []Finding) (Proved, error) {
	r.proved = append(r.proved, findings)
	proved := Proved{Tokens: 7}
	for _, finding := range findings {
		proof := Proof{Status: ProofUnproven}
		if r.prove != nil {
			proof = r.prove(finding)
		}
		proved.Proofs = append(proved.Proofs, proof)
	}
	return proved, nil
}

func (r *fakeRoles) Plan(_ context.Context, _ State, request PlanRequest) (Proposal, error) {
	r.requests = append(r.requests, request)
	if r.planErr != nil {
		return Proposal{}, r.planErr
	}
	plan := r.plans[0]
	if len(r.plans) > 1 {
		r.plans = r.plans[1:]
	}
	return plan, nil
}

func (r *fakeRoles) Work(context.Context, State, Task) (Handoff, error) {
	r.workers++
	if r.crashes > 0 {
		r.crashes--
		return Handoff{Crashed: "dial tcp 10.0.0.1:8001: i/o timeout", Stats: &tasks.Stats{TotalTokens: 500}}, nil
	}
	return Handoff{Result: "ok", Notes: "done", Stats: &tasks.Stats{TotalTokens: 1000, CachedPromptTokens: 400}}, nil
}

func (r *fakeRoles) Review(context.Context, State, string) (Review, error) {
	if r.review != nil {
		review := *r.review
		review.Findings = append([]Finding(nil), r.review.Findings...)
		return review, nil
	}
	return Review{Summary: "fine", Criteria: []CriterionResult{{Criterion: "works", Status: "met", Evidence: []string{"main.go:1"}}}, Tokens: 30}, nil
}

func (r *fakeRoles) Judge(_ context.Context, _ State, _ string, review Review) (Verdict, error) {
	r.judged = append(r.judged, review)
	verdict := r.verdicts[0]
	if len(r.verdicts) > 1 {
		r.verdicts = r.verdicts[1:]
	}
	return verdict, nil
}

func addOp(ref, check string) PlanOp {
	return PlanOp{Op: OpAdd, Ref: ref, Title: "task " + check, NextAction: "do", Validation: []string{"ok"}, Check: &Check{Shell: check}}
}

func onePlan(check string) Proposal {
	return Proposal{
		PlanSummary:  "do it",
		GoalCriteria: []string{"works"},
		Evidence:     []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify"}}, Status: "valid", Expect: ExpectPass}},
		Ops:          []PlanOp{addOp("a", check)},
	}
}

var done = Verdict{Done: true, Reason: "verified"}

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func newTestEngine(roles *fakeRoles, exec *fakeExec) (*Engine, *memoryStore, *clock) {
	store := &memoryStore{}
	c := &clock{now: time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)}
	if exec.outcomes == nil {
		exec.outcomes = map[string][]CheckOutcome{}
	}
	return &Engine{Store: store, Roles: roles, Exec: exec, Limits: DefaultLimits, Now: c.Now}, store, c
}

func start(auto bool) Start {
	return Start{ID: "goal-t", Goal: "ship it", Created: CreatedData{SessionID: "s", Adapter: "test", AutoApprove: auto}}
}

func TestEngineRunsGoalToDoneAndReplaysTheSameState(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{{Done: false, Reason: "gap", Gaps: []string{"missing totals"}, Tokens: 50}, done}}
	engine, store, _ := newTestEngine(roles, &fakeExec{})
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || state.Replans != 1 || state.Pass != 2 || roles.workers != 2 || state.TokensUsed != 2*600+2*30+50 {
		t.Fatalf("state = %+v", state)
	}
	if roles.requests[0].Mode != EvidenceProposal || roles.requests[1].Mode != EvidenceLocked {
		t.Fatalf("plan modes = %+v", roles.requests)
	}
	// Evidence runs once before the work; a replan does not repeat it.
	want := []string{EventCreated, EventPlanCreated, EventApproved, EventRunStarted, EventBaselineChecked,
		EventTaskStarted, EventTaskWorked, EventTaskChecked, EventVerificationStarted, EventVerificationFinished, EventReviewed, EventJudged, EventEscalated, EventReplanned,
		EventTaskStarted, EventTaskWorked, EventTaskChecked, EventVerificationStarted, EventVerificationFinished, EventReviewed, EventJudged, EventCompleted}
	if got := store.types(); !reflect.DeepEqual(got, want) {
		t.Fatalf("events =\n%v\nwant\n%v", got, want)
	}
	replayed, found, err := Replay(store.events)
	if err != nil || !found || !reflect.DeepEqual(replayed, state) {
		t.Fatalf("replay = %+v, %v, %v\nwant %+v", replayed, found, err, state)
	}
	if store.synced != len(store.events) {
		t.Fatalf("views synced %d times for %d events", store.synced, len(store.events))
	}
}

func TestEngineFailedPlannerLeavesGoalUnchanged(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}}
	engine, store, _ := newTestEngine(roles, &fakeExec{})
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	before := len(store.events)
	roles.planErr = errors.New("planner down")
	state, err := engine.Step(context.Background(), Revise{Edit: Edit{Target: EditPlan, Text: "split it"}})
	if err == nil || len(store.events) != before || state.Stage != AwaitingApproval || state.PendingEdit != nil {
		t.Fatalf("failed edit recorded events: err %v, events %d->%d, state %+v", err, before, len(store.events), state)
	}
}

// A first plan that never got approved leaves no evidence to lock, so a
// retry must let the planner propose evidence again.
func TestRetryBeforeFirstApprovalProposesEvidence(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}, verdicts: []Verdict{done}, planErr: errors.New("structured output invalid")}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	if _, err := engine.Step(context.Background(), start(true)); err == nil {
		t.Fatal("first plan succeeded; want it to fail")
	}
	roles.planErr = nil
	state, err := engine.Step(context.Background(), Retry{})
	if err != nil || roles.requests[len(roles.requests)-1].Mode != EvidenceProposal || len(state.Evidence.Items) != 1 {
		t.Fatalf("retry: mode %v, evidence %d, stage %s, %v", roles.requests[len(roles.requests)-1].Mode, len(state.Evidence.Items), state.Stage, err)
	}
}

// A check task's check that passes only while its tests fail is broken by
// the work it prepares; the final verification must not rerun it.
func TestCheckTaskChecksAreNotRerunAsRegressions(t *testing.T) {
	plan := onePlan("unused")
	plan.Ops = []PlanOp{
		{Op: OpAdd, Ref: "tests", Kind: KindCheck, Title: "write tests", NextAction: "write", Validation: []string{"ok"}, Check: &Check{Shell: "./run_tests.sh; test $? -ne 0"}},
		{Op: OpAdd, Ref: "impl", Title: "implement", NextAction: "do", Validation: []string{"ok"}, Check: &Check{Shell: "./run_tests.sh", WrittenBy: "tests"}},
	}
	failed := CheckOutcome{Status: CheckFailed, Reason: "exit 1: tests pass now"}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{"./run_tests.sh; test $? -ne 0": {{Status: CheckPassed, Reason: "exit 0"}, failed}}}
	roles := &fakeRoles{plans: []Proposal{plan}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || state.Stage != Done || state.Checks.RegressionTotal != 1 {
		t.Fatalf("stage %s %q, regressions %d, ran %v, %v", state.Stage, state.ExitReason, state.Checks.RegressionTotal, exec.ran, err)
	}
}

func TestEngineRetriesTaskCheckThenEscalates(t *testing.T) {
	failed := CheckOutcome{Status: CheckFailed, Reason: "exit 1: mismatch after 0.12s", Tail: "mismatch"}
	slower := CheckOutcome{Status: CheckFailed, Reason: "exit 1: mismatch after 0.31s", Tail: "mismatch"}
	other := CheckOutcome{Status: CheckFailed, Reason: "exit 1: other error", Tail: "other"}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{"check-1": {other, failed, slower, other, failed, slower}}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), {PlanSummary: "retry", Ops: []PlanOp{{Op: OpRevise, ID: "T1", NextAction: "try again"}}}}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	// A task retries while its failure changes; the same failure twice (timings
	// masked) fails it, and the same failure report twice stalls the goal.
	if state.Stage != Stalled || !strings.Contains(state.ExitReason, "no progress") || roles.workers != 6 {
		t.Fatalf("state = %s %q, workers %d", state.Stage, state.ExitReason, roles.workers)
	}
}

// A worker that loses its model is a failed attempt, not a stalled goal:
// the engine waits, checks the work, and retries the task.
func TestEngineRetriesWorkerThatLostItsModel(t *testing.T) {
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{"check-1": {{Status: CheckFailed, Reason: "exit 1: not done", Tail: "not done"}}}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}, verdicts: []Verdict{done}, crashes: 1}
	engine, store, _ := newTestEngine(roles, exec)
	var waits []time.Duration
	engine.Sleep = func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil }
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || state.Stage != Done || roles.workers != 2 || state.Tasks[0].Attempts != 2 {
		t.Fatalf("stage %s %q, workers %d, task %+v, %v", state.Stage, state.ExitReason, roles.workers, state.Tasks[0], err)
	}
	if !reflect.DeepEqual(waits, []time.Duration{WorkerCrashWait}) {
		t.Fatalf("waits = %v, want one %s", waits, WorkerCrashWait)
	}
	var crashed TaskWorkedData
	for _, event := range store.events {
		if event.Type == EventTaskWorked {
			_ = json.Unmarshal(event.Data, &crashed)
			break
		}
	}
	if crashed.Result != "crashed" || crashed.Status != TaskAttempted || !strings.Contains(crashed.Notes, "i/o timeout") {
		t.Fatalf("first attempt = %+v", crashed)
	}
}

// Stopping the goal during the wait interrupts it and keeps the work, so a
// resume runs the task's check first.
func TestEngineInterruptedWhileWaitingAfterWorkerCrash(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}, verdicts: []Verdict{done}, crashes: 1}
	exec := &fakeExec{}
	engine, _, _ := newTestEngine(roles, exec)
	ctx, cancel := context.WithCancel(context.Background())
	engine.Sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	state, err := engine.Step(ctx, start(true))
	if err != nil || state.Stage != Interrupted || state.Tasks[0].Status != TaskAttempted {
		t.Fatalf("stage %s, task %s, %v", state.Stage, state.Tasks[0].Status, err)
	}
	engine.Sleep = nil
	state, err = engine.Step(context.Background(), Resume{})
	if err != nil || state.Stage != Done || roles.workers != 1 || !slices.Contains(exec.ran, "check-1") {
		t.Fatalf("resumed: stage %s %q, workers %d, ran %v, %v", state.Stage, state.ExitReason, roles.workers, exec.ran, err)
	}
}

func TestEngineChargesOnlyRunningTime(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{"check-1": {{Status: CheckEnvBlocked, Reason: "network"}}}}
	engine, _, c := newTestEngine(roles, exec)
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	// Approval waits an hour; only the run counts.
	c.now = c.now.Add(time.Hour)
	state, err := engine.Step(context.Background(), Approve{})
	if err != nil || state.Stage != AwaitingInput || state.ActiveTime != 0 {
		t.Fatalf("paused = %+v, %v", state, err)
	}
}

func TestApplyRejectsIllegalTransitions(t *testing.T) {
	data, _ := json.Marshal(CreatedData{SessionID: "s"})
	created := eventing.GoalEvent{Type: EventCreated, GoalID: "goal-t", Revision: 1, Data: data}
	tests := []struct {
		name   string
		events []eventing.GoalEvent
		want   string
	}{
		{"approve before a plan", []eventing.GoalEvent{created, {Type: EventApproved, GoalID: "goal-t", Revision: 2}}, "not allowed in stage planning"},
		{"task before a run", []eventing.GoalEvent{created, {Type: EventTaskStarted, GoalID: "goal-t", Revision: 2}}, "not allowed"},
		{"revision gap", []eventing.GoalEvent{created, {Type: EventPlanCreated, GoalID: "goal-t", Revision: 3}}, "does not follow"},
		{"other goal", []eventing.GoalEvent{created, {Type: EventPlanCreated, GoalID: "goal-x", Revision: 2}}, "applied to goal"},
		{"unknown event", []eventing.GoalEvent{created, {Type: "Goal.Nope", GoalID: "goal-t", Revision: 2}}, "unknown goal event"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := Replay(test.events); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Replay() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestReplayUsesLatestGoalAndFlagsLegacy(t *testing.T) {
	data, _ := json.Marshal(CreatedData{SessionID: "s"})
	events := []eventing.GoalEvent{
		{Type: EventCreated, GoalID: "goal-old", Revision: 1},
		{Type: EventCreated, GoalID: "goal-new", Goal: "new", Revision: 1, Data: data},
	}
	state, found, err := Replay(events)
	if err != nil || !found || state.ID != "goal-new" || state.Stage != Planning {
		t.Fatalf("Replay() = %+v, %v, %v", state, found, err)
	}
	if _, found, err := Replay(events[:1]); !found || !errors.Is(err, ErrLegacy) {
		t.Fatalf("legacy Replay() = %v, %v", found, err)
	}
}

func TestEngineAsksToContinueWhenTokenBudgetIsSpent(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{{Done: false, Reason: "gap", Gaps: []string{"x"}}}}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	engine.Limits.MaxTokens = 500
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || !state.AwaitingBudget() || !strings.Contains(state.Question, "token budget") || roles.workers != 1 {
		t.Fatalf("state = %s %q, workers %d, %v", state.Stage, state.Question, roles.workers, err)
	}
	if _, err := engine.Step(context.Background(), Answer{Text: "continue", Defer: true}); err == nil || !strings.Contains(err.Error(), "only the user") {
		t.Fatalf("deferred answer = %v; want refused", err)
	}
	state, err = engine.Step(context.Background(), Answer{Text: "continue"})
	if err != nil || state.BudgetGrants != 1 || state.Answer != "" || roles.workers != 2 {
		t.Fatalf("continue: stage %s, grants %d, answer %q, workers %d, %v", state.Stage, state.BudgetGrants, state.Answer, roles.workers, err)
	}
	if limits := state.BudgetLimits(engine.Limits); limits.MaxTokens != 1000 {
		t.Fatalf("BudgetLimits = %+v; want 1000 tokens after one grant", limits)
	}
}

func TestEngineStopsAtBudgetWhenUserSaysStop(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{{Done: false, Reason: "gap", Gaps: []string{"x"}}}}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	engine.Limits.MaxTokens = 500
	state, err := engine.Step(context.Background(), start(true))
	if err != nil || !state.AwaitingBudget() {
		t.Fatalf("state = %s, %v", state.Stage, err)
	}
	state, err = engine.Step(context.Background(), Answer{Text: "stop"})
	if err != nil || state.Stage != Stopped || state.BudgetGrants != 0 {
		t.Fatalf("stop: stage %s, grants %d, %v", state.Stage, state.BudgetGrants, err)
	}
}

func TestEngineUnattendedEndsOverBudget(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{{Done: false, Reason: "gap", Gaps: []string{"x"}}}}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	engine.Limits.MaxTokens = 500
	in := start(true)
	in.Created.Unattended = true
	state, err := engine.Step(context.Background(), in)
	if err != nil || state.Stage != OverBudget || !strings.Contains(state.ExitReason, "token budget") || state.NextCommand() != "/goal:resume" {
		t.Fatalf("state = %s %q, next %q, %v", state.Stage, state.ExitReason, state.NextCommand(), err)
	}
	workers := roles.workers
	// /goal:resume continues where the goal stopped, with another budget.
	state, err = engine.Step(context.Background(), Resume{})
	if err != nil || state.BudgetGrants != 1 || roles.workers <= workers || len(roles.requests) != 2 {
		t.Fatalf("resume: stage %s %q, grants %d, workers %d->%d, plans %d, %v", state.Stage, state.ExitReason, state.BudgetGrants, workers, roles.workers, len(roles.requests), err)
	}
}

func TestBudgetGrantOnlyAfterOverBudget(t *testing.T) {
	state := State{Stage: Working, PausedFrom: Working}
	if err := state.applyRunStarted(RunStartedData{BudgetGranted: true}, time.Now()); err == nil {
		t.Fatal("granted a budget to a running goal")
	}
	state = State{Stage: OverBudget, PausedFrom: Replanning}
	if err := state.applyRunStarted(RunStartedData{}, time.Now()); err == nil {
		t.Fatal("ran an over_budget goal without a grant")
	}
	if err := state.applyRunStarted(RunStartedData{BudgetGranted: true}, time.Now()); err != nil || state.Stage != Replanning || state.BudgetGrants != 1 {
		t.Fatalf("grant: stage %s, grants %d, %v", state.Stage, state.BudgetGrants, err)
	}
}

func TestApplyPatchOwnsTaskIdentity(t *testing.T) {
	state := State{ID: "goal-p", Tasks: []Task{
		{ID: "goal-p-T1", Title: "done", Status: TaskDone, Check: Check{Shell: "a"}},
		{ID: "goal-p-T2", Title: "keep", Status: TaskPending, Check: Check{Shell: "b"}, Attempts: 1},
		{ID: "goal-p-T3", Title: "broken", Status: TaskFailed, Check: Check{Shell: "c"}, Attempts: 2},
	}}
	ops := []PlanOp{
		{Op: OpRevise, ID: "T3", NextAction: "new approach"},
		{Op: OpAdd, Ref: "tests", Kind: KindCheck, Title: "write test", Validation: []string{"ok"}, Check: &Check{Argv: []string{"test", "-e", "x_test.go"}}},
		{Op: OpAdd, Ref: "impl", Title: "implement", Validation: []string{"ok"}, DependsOn: []string{"T2"}, Check: &Check{Argv: []string{"go", "test"}, WrittenBy: "tests"}},
	}
	patch, err := ApplyPatch(state, ops)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, task := range patch.Tasks {
		ids = append(ids, state.ShortTaskID(task.ID)+":"+string(task.Status))
	}
	if want := []string{"T2:pending", "T3:pending", "T4:pending", "T5:pending"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("tasks = %v, want %v", ids, want)
	}
	impl := patch.Tasks[3]
	if impl.Check.WrittenBy != "goal-p-T4" || !reflect.DeepEqual(impl.DependsOn, []string{"goal-p-T2", "goal-p-T4"}) || impl.CheckStatus != "pending-goal-p-T4" {
		t.Fatalf("impl = %+v", impl)
	}
	if patch.Tasks[1].Attempts != 2 || patch.Tasks[1].NextAction != "new approach" {
		t.Fatalf("revised task lost history: %+v", patch.Tasks[1])
	}
	for name, ops := range map[string][]PlanOp{
		"done task":         {{Op: OpRevise, ID: "T1", Title: "again"}},
		"failed left as is": {{Op: OpRevise, ID: "T2", Title: "x"}},
		"drop no reason":    {{Op: OpDrop, ID: "T3"}},
		"unknown dep":       {{Op: OpDrop, ID: "T3", Reason: "x"}, {Op: OpAdd, Ref: "n", Title: "n", Check: &Check{Shell: "n"}, DependsOn: []string{"nope"}}},
		"unknown op":        {{Op: "rename", ID: "T2"}},
	} {
		if _, err := ApplyPatch(state, ops); err == nil {
			t.Errorf("%s: patch accepted", name)
		}
	}
	if _, err := ApplyPatch(state, []PlanOp{{Op: OpDrop, ID: "goal-p-T3", Reason: "obsolete"}}); err != nil {
		t.Fatalf("drop by full ID: %v", err)
	}
}

func TestVerdictMustAddressBlockingFindings(t *testing.T) {
	proof := &Proof{Status: ProofConfirmed, Kind: ProofTest, Command: "go test ./... -run TestRegistered"}
	review := Review{Findings: []Finding{{Severity: "blocker", File: "main.go", Line: 2, Problem: "never registered", Fix: "register it", Proof: proof}, {Severity: "minor", File: "a.md", Problem: "typo"}}}
	for name, test := range map[string]struct {
		verdict Verdict
		want    string
	}{
		"unaddressed":      {Verdict{Done: true, Reason: "x"}, "address blocker finding F1"},
		"accepted is done": {Verdict{Done: true, Reason: "x", Decisions: []FindingDecision{{Index: 1, Decision: "accept"}}}, "conflicts with accepted"},
		"bare dismissal":   {Verdict{Done: true, Reason: "x", Decisions: []FindingDecision{{Index: 1, Decision: "dismiss"}}}, "needs a reason"},
		"unknown index":    {Verdict{Reason: "x", Decisions: []FindingDecision{{Index: 3, Decision: "accept"}}}, "does not name"},
		"no reason":        {Verdict{Decisions: []FindingDecision{{Index: 1, Decision: "accept"}}}, "reason is required"},
	} {
		if err := test.verdict.Validate(review); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: error = %v, want %q", name, err, test.want)
		}
	}
	dismissed := Verdict{Done: true, Reason: "intended", Decisions: []FindingDecision{{Index: 1, Decision: "dismiss", Reason: "registered elsewhere"}}}
	if err := dismissed.Validate(review); err != nil {
		t.Fatalf("reasoned dismissal rejected: %v", err)
	}
	accepted := Verdict{Reason: "gap", Gaps: []string{"no docs"}, Decisions: []FindingDecision{{Index: 1, Decision: "accept"}, {Index: 2, Decision: "dismiss", Reason: "cosmetic"}}}
	failures := accepted.Failures(review)
	if len(failures) != 2 || failures[0].Source != "judge" || failures[1].Source != "review" || failures[1].Check != "main.go:2" || !strings.Contains(failures[1].Reason, "fix: register it") || failures[1].Proof != proof {
		t.Fatalf("failures = %+v", failures)
	}
}

// The fix of a confirmed test proof is graded by the proof's own command.
func TestPlanMustGradeFixWithProofCommand(t *testing.T) {
	state := State{Failures: []Failure{
		{Source: "review", Check: "main.go:2", Proof: &Proof{Status: ProofConfirmed, Kind: ProofTest, Command: "sh tests/registered.sh", Files: []string{"tests/registered.sh"}}},
		{Source: "review", Check: "main.go:1", Proof: &Proof{Status: ProofConfirmed, Kind: ProofMutation, Command: "true"}},
	}}
	unrelated := []Task{{ID: "T2", Check: Check{Shell: "go test ./..."}}}
	if err := requireProofChecks(state, unrelated); err == nil || !strings.Contains(err.Error(), `{"shell":"sh tests/registered.sh"}`) || !strings.Contains(err.Error(), "tests/registered.sh") {
		t.Fatalf("plan without the proof check: %v", err)
	}
	for _, check := range []Check{{Shell: "sh tests/registered.sh"}, {Argv: []string{"sh", "tests/registered.sh"}}} {
		if err := requireProofChecks(state, append(unrelated, Task{ID: "T3", Check: check})); err != nil {
			t.Fatalf("plan grading the fix with %+v: %v", check, err)
		}
	}
}

// Only a finding the harness confirmed can block: an unproven blocker needs
// no decision and cannot stop done=true.
func TestVerdictIgnoresUnprovenBlockers(t *testing.T) {
	for _, status := range []string{ProofRejected, ProofInconclusive, ProofUnproven, ProofSkipped, ProofOutOfScope} {
		review := Review{Findings: []Finding{{Severity: "blocker", File: "main.go", Line: 2, Problem: "never registered", Proof: &Proof{Status: status}}}}
		if review.BlockingFindings() != 0 {
			t.Fatalf("%s finding counts as blocking", status)
		}
		verdict := Verdict{Done: true, Reason: "checks prove it", Decisions: []FindingDecision{{Index: 1, Decision: "accept"}}}
		if err := verdict.Validate(review); err != nil {
			t.Fatalf("%s finding blocked done: %v", status, err)
		}
	}
}

func TestEngineProvesClaimedFindingsBeforeTheJudge(t *testing.T) {
	var findings []Finding
	for i := 1; i <= MaxProvedFindings+2; i++ {
		findings = append(findings, Finding{Severity: "major", File: "main.go", Line: i, Problem: fmt.Sprintf("major %d", i)})
	}
	findings = append(findings,
		Finding{Severity: "blocker", File: "main.go", Line: 99, Problem: "blocker"},
		Finding{Severity: "minor", File: "main.go", Line: 1, Problem: "minor"},
		Finding{Severity: "major", File: "other.go", Line: 1, Problem: "outside", Proof: &Proof{Status: ProofOutOfScope}},
	)
	roles := &fakeRoles{
		plans:    []Proposal{onePlan("check-1")},
		verdicts: []Verdict{done},
		review:   &Review{Summary: "found", Criteria: []CriterionResult{{Criterion: "works", Status: "met", Evidence: []string{"main.go:1"}}}, Findings: findings, Tokens: 30},
		prove: func(finding Finding) Proof {
			if finding.Severity == "blocker" {
				return Proof{Status: ProofConfirmed, Kind: ProofTest, Command: "go test ./..."}
			}
			return Proof{Status: ProofRejected, Reason: "test passed"}
		},
	}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if len(roles.proved) != 1 || len(roles.proved[0]) != MaxProvedFindings || roles.proved[0][0].Problem != "blocker" {
		t.Fatalf("proved = %+v, want %d findings, the blocker first", roles.proved, MaxProvedFindings)
	}
	judged := roles.judged[0]
	statuses := map[string]string{}
	for _, finding := range judged.Findings {
		statuses[finding.Problem] = finding.ProofStatus()
	}
	if statuses["blocker"] != ProofConfirmed || statuses["major 1"] != ProofRejected || statuses["major 5"] != ProofSkipped || statuses["major 7"] != ProofSkipped || statuses["minor"] != "" || statuses["outside"] != ProofOutOfScope {
		t.Fatalf("proof statuses = %v", statuses)
	}
	if judged.BlockingFindings() != 1 || judged.Tokens != 37 {
		t.Fatalf("judged review blocking %d, tokens %d", judged.BlockingFindings(), judged.Tokens)
	}
	if state.Review == nil || state.Review.BlockingFindings() != 1 {
		t.Fatalf("state review = %+v", state.Review)
	}
}

// Verification reports each check as it finishes, then the prover, the
// review and the judge, so a long verification is not silent.
func TestEngineReportsEachVerificationStep(t *testing.T) {
	roles := &fakeRoles{
		plans:    []Proposal{onePlan("check-1")},
		verdicts: []Verdict{done},
		review:   &Review{Summary: "found", Criteria: []CriterionResult{{Criterion: "works", Status: "met"}}, Findings: []Finding{{Severity: "major", File: "main.go", Line: 3, Problem: "bug"}}},
	}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	var progress []string
	engine.Notify = func(_ context.Context, message string) {
		progress = append(progress, strings.SplitN(message, "\n", 2)[0])
	}
	if state, err := engine.Step(context.Background(), start(true)); err != nil || state.Stage != Done {
		t.Fatalf("stage %s, %v", state.Stage, err)
	}
	want := []string{
		"goal plan v1: 1 task to run",
		"goal pass 1 task 1/1 T1 worker starting: task check-1",
		"goal overall verification started",
		"goal check 1/2 E1 passed: verify",
		"goal check 2/2 regression T1 passed: shell: check-1",
		"goal review started",
		"goal prover started: 1 findings",
		"goal review: 1 findings (0 blocking)",
		"goal judge: ",
	}
	at := 0
	for _, line := range progress {
		if at < len(want) && strings.HasPrefix(line, want[at]) {
			at++
		}
	}
	if at < len(want) {
		t.Fatalf("progress lacks %q in order:\n%s", want[at], strings.Join(progress, "\n"))
	}
}

// mapWorkspace serves evidence files from a map; absent files are missing.
type mapWorkspace map[string]string

func (w mapWorkspace) EvidenceFiles(Check) []string {
	var files []string
	for rel := range w {
		files = append(files, rel)
	}
	return files
}

func (w mapWorkspace) FileHash(rel string) string {
	if hash, ok := w[rel]; ok {
		return hash
	}
	return MissingFile
}

func TestTamperedReportsKindAndAcceptingDeletionSticks(t *testing.T) {
	workspace := mapWorkspace{"a_test.go": "1", "b_test.go": "1"}
	state := State{Evidence: Evidence{Items: []EvidenceItem{{ID: "E1"}}}}
	state.mergeFrozen(Freeze(workspace, state, false))
	delete(workspace, "a_test.go")
	workspace["b_test.go"] = "2"
	tampered := Tampered(workspace, state)
	if want := []string{"E1 a_test.go (deleted)", "E1 b_test.go (modified)"}; !reflect.DeepEqual(tampered, want) {
		t.Fatalf("tampered = %v, want %v", tampered, want)
	}
	question := TamperedQuestion(tampered)
	for _, want := range []string{"git diff -- a_test.go b_test.go", "false positive", "coverage was not dropped"} {
		if !strings.Contains(question, want) {
			t.Fatalf("question missing %q:\n%s", want, question)
		}
	}
	state.mergeFrozen(Freeze(workspace, state, true))
	if got := Tampered(workspace, state); got != nil {
		t.Fatalf("accepted changes still tampered: %v", got)
	}
}

func TestRetryFeedbackIsKeptForLaterReplans(t *testing.T) {
	state := State{Stage: Done, Pass: 1}
	event, err := json.Marshal(RetryData{Reason: "user requested retry; user feedback: keep alias", Feedback: "keep alias"})
	if err != nil {
		t.Fatal(err)
	}
	if err := state.apply(eventing.GoalEvent{Type: EventRetryRequested, Data: event}); err != nil {
		t.Fatal(err)
	}
	if got := state.Entries(EntryFeedback, 1); len(got) != 1 || !strings.Contains(got[0], "retry requested: keep alias") {
		t.Fatalf("feedback = %v", got)
	}
}

func TestRetryReplansAPausedGoalAndMayReviseEvidence(t *testing.T) {
	revised := onePlan("check-2")
	revised.Evidence = []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify-narrow"}}, Status: "valid"}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), revised, onePlan("check-3")}}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{"check-1": {{Status: CheckEnvBlocked, Reason: "network"}}}}
	engine, _, _ := newTestEngine(roles, exec)
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	if state, err := engine.Step(context.Background(), Approve{}); err != nil || state.Stage != AwaitingInput {
		t.Fatalf("paused = %+v, %v", state, err)
	}
	state, err := engine.Step(context.Background(), Retry{Reason: "the criterion is wrong, drop it"})
	if err != nil || state.Stage != AwaitingApproval || state.Question != "" {
		t.Fatalf("retry from awaiting_input = %+v, %v", state, err)
	}
	request := roles.requests[1]
	if request.Mode != EvidenceRetry || !strings.Contains(request.Reason, "while paused on:") || !strings.Contains(request.Reason, "user feedback: the criterion is wrong") {
		t.Fatalf("retry plan request = %+v", request)
	}
	// Without feedback a retry keeps the approved evidence.
	if _, err := engine.Step(context.Background(), Retry{}); err != nil {
		t.Fatal(err)
	}
	if mode := roles.requests[2].Mode; mode != EvidenceLocked {
		t.Fatalf("plain retry mode = %v", mode)
	}
}

func TestPlanDiffShowsWhatChangedFromThePreviousVersion(t *testing.T) {
	before := State{
		ID:          "g",
		PlanVersion: 3,
		Evidence: Evidence{Version: 1, Criteria: []string{"command removed", "unrelated edits are restored"}, Items: []EvidenceItem{
			{ID: "E1", Check: Check{Argv: []string{"./scripts/check.sh"}}, Covers: "no refs"},
			{ID: "E2", Check: Check{Argv: []string{"go", "test", "./..."}}},
		}},
		Tasks: []Task{
			{ID: "g-T1", Title: "remove command", NextAction: "restore unrelated paths, then remove", Status: TaskPending, Check: Check{Shell: "a"}},
			{ID: "g-T2", Title: "remove docs", NextAction: "edit docs", Status: TaskPending, Check: Check{Shell: "b"}},
			{ID: "g-T3", Title: "verifier", Status: TaskDone, Check: Check{Shell: "c"}},
		},
	}
	after := before.Clone()
	after.PlanVersion, after.Evidence.Version = 4, 2
	after.Evidence.Criteria = []string{"command removed"}
	after.Evidence.Items = []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"./scripts/check.sh", "--narrow"}}, Covers: "no refs"}}
	after.Tasks[0].NextAction = "remove; leave other files alone"
	after.Tasks[1].Status = TaskSuperseded
	after.Tasks = append(after.Tasks, Task{ID: "g-T4", Title: "update docs", Kind: KindCheck, NextAction: "edit docs/cli.md", Status: TaskPending, Check: Check{Shell: "d"}})
	diff := PlanDiff(before, after)
	for _, want := range []string{
		"### Changes from plan v3 to v4 (evidence v1 to v2)",
		"- − unrelated edits are restored",
		"  - check: − `./scripts/check.sh`", "  - check: + `./scripts/check.sh --narrow`",
		"- − E2 `go test ./...`",
		"- ~ T1 remove command", "  - next action: − restore unrelated paths, then remove", "  - next action: + remove; leave other files alone",
		"- + T4 update docs (check)", "  - next action: edit docs/cli.md",
		"- − T2 remove docs",
	} {
		if !strings.Contains(diff, want) {
			t.Fatalf("diff missing %q:\n%s", want, diff)
		}
	}
	if strings.Contains(diff, "verifier") {
		t.Fatalf("diff shows a finished task:\n%s", diff)
	}
	if PlanDiff(after, after) != "" || PlanDiff(State{}, after) != "" {
		t.Fatal("diff without a new plan version")
	}
}

// blockedRoles reports every worker attempt as blocked with notes.
type blockedRoles struct {
	*fakeRoles
	notes string
}

func (r blockedRoles) Work(context.Context, State, Task) (Handoff, error) {
	r.workers++
	return Handoff{Result: "blocked", Notes: r.notes}, nil
}

// evidenceExec freezes x_test.go as the evidence of every check.
type evidenceExec struct{ *fakeExec }

func (evidenceExec) EvidenceFiles(Check) []string { return []string{"x_test.go"} }

func TestWorkTaskBlockedOnEvidenceReplansInsteadOfAskingForAccess(t *testing.T) {
	roles := blockedRoles{fakeRoles: &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}}, notes: "git restore x_test.go: Operation not permitted; grant write access"}
	engine, store, _ := newTestEngine(roles.fakeRoles, &fakeExec{})
	engine.Roles, engine.Exec = roles, evidenceExec{&fakeExec{outcomes: map[string][]CheckOutcome{}}}
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	state, err := engine.Step(context.Background(), Approve{})
	if err != nil {
		t.Fatal(err)
	}
	if types := store.types(); !Contains(types, EventEscalated) || Contains(types, EventPaused) {
		t.Fatalf("a blocked work task on evidence must replan, not pause: events = %v, question = %q", types, state.Question)
	}
	recorded, _ := json.Marshal(store.events)
	if len(roles.requests) < 2 || !strings.Contains(string(recorded), "move that change into a check task") || !strings.Contains(string(recorded), "x_test.go") {
		t.Fatalf("replan did not name the protected files: %d plans, events %s", len(roles.requests), recorded)
	}
}

func TestBlockedVerificationKeepsOutputAndDeferredAnswerWaitsForResume(t *testing.T) {
	blocked := CheckOutcome{Status: CheckEnvBlocked, Reason: "exit 1: sandbox denied filesystem /etc/hosts", Tail: "line 1\nopen /etc/hosts: Operation not permitted"}
	evidence := Check{Argv: []string{"verify"}}.Key()
	passed := CheckOutcome{Status: CheckPassed, Reason: "exit 0"}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{evidence: {passed, blocked}}}
	engine, store, _ := newTestEngine(&fakeRoles{plans: []Proposal{onePlan("check-1")}, verdicts: []Verdict{done}}, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingInput || len(state.Blocked) != 1 || state.Blocked[0].Tail != blocked.Tail {
		t.Fatalf("blocked pause = %s, blocked %+v", state.Stage, state.Blocked)
	}
	if !strings.Contains(state.Question, "open /etc/hosts: Operation not permitted") || !strings.Contains(state.Question, "/goal:why") {
		t.Fatalf("question hides the output:\n%s", state.Question)
	}
	if report := FailureReport(state); !strings.Contains(report, "Blocked by the sandbox") || !strings.Contains(report, "line 1\nopen /etc/hosts") {
		t.Fatalf("report =\n%s", report)
	}

	ran := len(exec.ran)
	state, err = engine.Step(context.Background(), Answer{Text: "rerun", Defer: true})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Verifying || state.Blocked != nil || len(exec.ran) != ran || store.events[len(store.events)-1].Type != EventAnswered {
		t.Fatalf("deferred answer ran the goal: stage %s, checks %d->%d, last event %s", state.Stage, ran, len(exec.ran), store.events[len(store.events)-1].Type)
	}
	state, err = engine.Step(context.Background(), Resume{})
	if err != nil || state.Stage != Done {
		t.Fatalf("resume = %s, %v", state.Stage, err)
	}
}

func TestDeferredAnswerCannotAcceptEvidenceOrReplan(t *testing.T) {
	engine, store, _ := newTestEngine(&fakeRoles{plans: []Proposal{onePlan("check-1")}}, &fakeExec{})
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	if err := engine.emit(EventApproved, "approved", "", nil); err != nil {
		t.Fatal(err)
	}
	if err := engine.pause(AskerHarness, "changed?", []string{"E1 a_test.go (modified)"}, nil); err != nil {
		t.Fatal(err)
	}
	before := len(store.events)
	if _, err := engine.Step(context.Background(), Answer{Text: "accept", Defer: true}); err == nil || len(store.events) != before {
		t.Fatalf("deferred answer accepted changed evidence: err %v, events %d->%d", err, before, len(store.events))
	}

	// An answer from chat that needs a new plan is recorded without running
	// the planner; the user's /goal:resume plans with it.
	roles := &fakeRoles{plans: []Proposal{{NeedsHuman: true, Questions: []Question{{Question: "which rows?"}}}, onePlan("check-1")}, verdicts: []Verdict{done}}
	planning, _, _ := newTestEngine(roles, &fakeExec{})
	state, err := planning.Step(context.Background(), start(true))
	if err != nil || state.Question == "" {
		t.Fatalf("planner question = %s %q, %v", state.Stage, state.Question, err)
	}
	state, err = planning.Step(context.Background(), Answer{Text: "all", Defer: true})
	if err != nil || !state.AnswerAwaitsPlan() || len(roles.requests) != 1 {
		t.Fatalf("deferred answer: stage %s, answer %q, plans %d, %v", state.Stage, state.Answer, len(roles.requests), err)
	}
	if state, err = planning.Step(context.Background(), Resume{}); err != nil || state.Stage != Done || len(roles.requests) != 2 {
		t.Fatalf("resume after a recorded answer: stage %s, plans %d, %v", state.Stage, len(roles.requests), err)
	}
}

// A task check that runs the evidence script directly is the same check: it
// runs once in verification. A passing check whose output reports a failure
// reaches the planner when a failing check stops verification before the
// judge could weigh it.
func TestVerificationRunsAScriptOnceAndTellsThePlannerAboutSuspectPasses(t *testing.T) {
	plan := Proposal{
		PlanSummary:  "do it",
		GoalCriteria: []string{"works"},
		Evidence: []EvidenceItem{
			{ID: "E1", Check: Check{Argv: []string{"bash", "tests/v.sh"}}, Status: "valid"},
			{ID: "E2", Check: Check{Argv: []string{"cli-full"}}, Status: "valid"},
		},
		Ops: []PlanOp{{Op: OpAdd, Ref: "a", Title: "task", NextAction: "do", Validation: []string{"ok"}, Check: &Check{Argv: []string{"./tests/v.sh"}}}},
	}
	script, direct, suspect := plan.Evidence[0].Check.Key(), plan.Ops[0].Check.Key(), plan.Evidence[1].Check.Key()
	baseline := CheckOutcome{Status: CheckPassed, Reason: "exit 0"}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{
		script:  {baseline, {Status: CheckFailed, Reason: "exit 1: FAIL"}},
		suspect: {baseline, {Status: CheckPassed, Reason: "exit 0, but the output reports a failure: FAIL: x", Suspect: true}},
	}}
	ask := Proposal{NeedsHuman: true, Questions: []Question{{Question: "which approach?"}}}
	engine, _, _ := newTestEngine(&fakeRoles{plans: []Proposal{plan, ask}}, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{script, suspect, direct, script, suspect}; !slices.Equal(exec.ran, want) {
		t.Fatalf("checks ran %q, want %q (the task's direct run of the script repeated)", exec.ran, want)
	}
	if len(state.Failures) != 1 || state.Failures[0].Source != "E1" {
		t.Fatalf("failures = %+v", state.Failures)
	}
	if len(state.Suspect) != 1 || state.Suspect[0].Source != "E2" || !strings.Contains(state.Suspect[0].Reason, "FAIL: x") {
		t.Fatalf("suspect passes = %+v", state.Suspect)
	}
}

// A check whose output names a fresh temp directory each run never fails
// "the same way". The attempt cap still hands the task to the planner, and
// the same check failing again after the replan pauses for the user instead
// of replanning until the budget runs out.
func TestChecksThatFailDifferentlyEveryRunStillStop(t *testing.T) {
	check := Check{Shell: "check-1"}.Key()
	var failures []CheckOutcome
	for _, dir := range []string{"VqWIcB", "HPxBFk", "abcDEF", "QwErTy", "zzTopX", "mnOPqr"} {
		failures = append(failures, CheckOutcome{Status: CheckFailed, Reason: "exit 1: FAIL: see /tmp/run." + dir + "/run.log"})
	}
	revise := Proposal{PlanSummary: "another way", Ops: []PlanOp{{Op: OpRevise, ID: "T1", NextAction: "try another way"}}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), revise}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, &fakeExec{outcomes: map[string][]CheckOutcome{check: failures}})
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingInput || !strings.Contains(state.Question, "failed again after the planner changed course") {
		t.Fatalf("stage %s, question %q", state.Stage, state.Question)
	}
	if roles.workers != 2*MaxTaskAttempts || len(roles.requests) != 2 {
		t.Fatalf("workers %d, plans %d; want %d workers over one replan", roles.workers, len(roles.requests), 2*MaxTaskAttempts)
	}
	if len(state.Failures) != 1 || !strings.Contains(state.Failures[0].Reason, "still failing after 3 attempts") {
		t.Fatalf("failures = %+v", state.Failures)
	}

	// The answer goes to the replan; it does not pause on the same repeat.
	state, err = engine.Step(context.Background(), Answer{Text: "split the task"})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || len(roles.requests) != 3 {
		t.Fatalf("after answer: stage %s, plans %d, question %q", state.Stage, len(roles.requests), state.Question)
	}
}

// cancelOnPlan cancels the run during the planner call numbered at, as Esc
// does while a replan runs.
type cancelOnPlan struct {
	*fakeRoles
	at     int
	cancel context.CancelFunc
}

func (r *cancelOnPlan) Plan(ctx context.Context, state State, request PlanRequest) (Proposal, error) {
	if len(r.requests)+1 == r.at {
		r.requests = append(r.requests, request)
		r.cancel()
		return Proposal{}, ctx.Err()
	}
	return r.fakeRoles.Plan(ctx, state, request)
}

// A replan cancelled mid-way, for example with Esc, keeps its place:
// /goal:resume continues the replan with the budget and approval intact,
// and /goal:stop still ends the goal.
func interruptedReplan(t *testing.T) (*Engine, *cancelOnPlan, State) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	roles := &cancelOnPlan{fakeRoles: &fakeRoles{plans: []Proposal{onePlan("check-1"), {PlanSummary: "again", Ops: []PlanOp{addOp("b", "check-2")}}}, verdicts: []Verdict{done}}, at: 2, cancel: cancel}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{Check{Argv: []string{"verify"}}.Key(): {{Status: CheckPassed, Reason: "exit 0"}, {Status: CheckFailed, Reason: "exit 1: FAIL"}}}}
	engine, _, _ := newTestEngine(roles.fakeRoles, exec)
	engine.Roles = roles
	state, _ := engine.Step(ctx, start(true))
	if state.Stage != Interrupted || state.PausedFrom != Replanning {
		t.Fatalf("cancelled replan left stage %s (from %s)", state.Stage, state.PausedFrom)
	}
	return engine, roles, state
}

func TestInterruptedReplanResumesAsAReplan(t *testing.T) {
	engine, roles, interrupted := interruptedReplan(t)
	state, err := engine.Step(context.Background(), Resume{})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || len(roles.requests) != 3 || roles.requests[2].Mode != EvidenceLocked || !state.AutoApprove {
		t.Fatalf("resume: stage %s, plans %d, auto %v", state.Stage, len(roles.requests), state.AutoApprove)
	}
	if state.TokensUsed < interrupted.TokensUsed || state.WorkerAttempts < interrupted.WorkerAttempts || state.Replans != 1 {
		t.Fatalf("resume reset progress: tokens %d, workers %d, replans %d", state.TokensUsed, state.WorkerAttempts, state.Replans)
	}

	engine, _, _ = interruptedReplan(t)
	if state, err = engine.Step(context.Background(), Stop{}); err != nil || state.Stage != Stopped {
		t.Fatalf("stop on an interrupted goal: %s, %v", state.Stage, err)
	}
	engine, _, _ = interruptedReplan(t)
	if state, err = engine.Step(context.Background(), Retry{}); err != nil || state.Stage == Interrupted {
		t.Fatalf("retry on an interrupted goal: %s, %v", state.Stage, err)
	}
}

func TestScriptKeyMatchesOneScriptRunTwoWays(t *testing.T) {
	same := [][]string{{"bash", "tests/v.sh", "-x"}, {"sh", "./tests/v.sh", "-x"}, {"./tests/v.sh", "-x"}}
	for _, argv := range same[1:] {
		if got, want := (Check{Argv: argv}).ScriptKey(), (Check{Argv: same[0]}).ScriptKey(); got != want {
			t.Errorf("%q key %q, want %q", argv, got, want)
		}
	}
	for _, argv := range [][]string{{"v.sh", "-x"}, {"bash", "-c", "tests/v.sh -x"}, {"./tests/v.sh"}} {
		if (Check{Argv: argv}).ScriptKey() == (Check{Argv: same[0]}).ScriptKey() {
			t.Errorf("%q shares a key with %q", argv, same[0])
		}
	}
}
