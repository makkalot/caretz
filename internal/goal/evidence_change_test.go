package goal

import (
	"context"
	"strings"
	"testing"
)

type acceptAllChecks struct{}

func (acceptAllChecks) Validate(context.Context, Check) error { return nil }

// evidenceChangeGoal runs a goal whose evidence E1 fails once, after which
// the planner proposes replacing E1 and then plans one more task.
func evidenceChangeGoal(t *testing.T, afterDecision ...Proposal) (*Engine, *fakeRoles, *fakeExec, EvidenceChange) {
	t.Helper()
	change := EvidenceChange{
		Why:         "E1 runs the legacy suite, which the issue retires",
		StillProves: "the new suite covers every criterion",
		Evidence:    []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify", "--new"}}, Covers: "new suite", Status: "valid", Expect: ExpectPass}},
	}
	plans := append([]Proposal{onePlan("check-1"), {EvidenceChange: &change}}, afterDecision...)
	roles := &fakeRoles{plans: plans, verdicts: []Verdict{done}}
	// E1 passes before the work and fails at verification.
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{
		Check{Argv: []string{"verify"}}.Key(): {{Status: CheckPassed, Reason: "exit 0"}, {Status: CheckFailed, Reason: "exit 1: legacy suite"}},
	}}
	engine, _, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), start(true))
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingInput || state.PendingEvidence == nil || !strings.Contains(state.Question, "~ changes E1: `verify` → `verify --new`") {
		t.Fatalf("stage %s, pending %v, question:\n%s", state.Stage, state.PendingEvidence, state.Question)
	}
	if state.Evidence.Items[0].Check.Key() != (Check{Argv: []string{"verify"}}).Key() {
		t.Fatal("the planner changed the evidence on its own")
	}
	return engine, roles, exec, change
}

func TestEvidenceChangeNeedsTheUsersOwnDecision(t *testing.T) {
	engine, _, _, _ := evidenceChangeGoal(t)
	for _, answer := range []string{EvidenceAccept, EvidenceKeep} {
		if _, err := engine.Step(context.Background(), Answer{Text: answer, Defer: true}); err == nil || !strings.Contains(err.Error(), "only the user") {
			t.Fatalf("deferred %q: %v", answer, err)
		}
	}
}

func TestKeepingTheEvidenceReplansWithinItAndBlocksTheSameProposal(t *testing.T) {
	work := Proposal{PlanSummary: "fix the legacy path", Ops: []PlanOp{addOp("b", "check-2")}}
	engine, roles, _, change := evidenceChangeGoal(t, work)
	state, err := engine.Step(context.Background(), Answer{Text: "Keep"})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || state.PendingEvidence != nil || !Contains(state.RejectedEvidence, change.Key()) {
		t.Fatalf("stage %s, pending %v, rejected %v", state.Stage, state.PendingEvidence, state.RejectedEvidence)
	}
	if got := state.Evidence.Items[0].Check.Label(); got != "verify" {
		t.Fatalf("evidence changed to %s", got)
	}
	if !strings.Contains(roles.requests[2].Reason, "replan") {
		t.Fatalf("keep did not replan: %+v", roles.requests[2])
	}

	// The planner cannot bring the declined change back.
	failing := state
	failing.Failures = []Failure{{Source: "E1", Status: CheckFailed}}
	if err := ValidateEvidenceChange(context.Background(), acceptAllChecks{}, failing, change); err == nil || !strings.Contains(err.Error(), "already kept") {
		t.Fatalf("declined change accepted again: %v", err)
	}
}

func TestAcceptingTheEvidenceChangeRevisesAndContinues(t *testing.T) {
	revision := Proposal{PlanSummary: "verify with the new suite", Ops: []PlanOp{addOp("b", "check-2")}}
	engine, roles, exec, change := evidenceChangeGoal(t)
	revision.Evidence = change.Evidence
	roles.plans = []Proposal{revision}
	state, err := engine.Step(context.Background(), Answer{Text: "accept"})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || state.Evidence.Items[0].Check.Label() != "verify --new" {
		t.Fatalf("stage %s, evidence %s", state.Stage, state.Evidence.Items[0].Check.Label())
	}
	if last := roles.requests[len(roles.requests)-1]; last.Mode != EvidenceRevision || !strings.Contains(last.Reason, "accepted") {
		t.Fatalf("accept did not run an evidence revision: %+v", last)
	}
	if !strings.Contains(strings.Join(exec.ran, "\n"), "'verify' '--new'") {
		t.Fatalf("the accepted evidence never ran: %q", exec.ran)
	}
}

func TestAcceptedChangeThatThePlanDepartsFromWaitsForReview(t *testing.T) {
	engine, roles, _, _ := evidenceChangeGoal(t)
	roles.plans = []Proposal{{
		PlanSummary: "verify differently",
		Evidence:    []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify", "--other"}}, Covers: "other", Status: "valid"}},
		Ops:         []PlanOp{addOp("b", "check-2")},
	}}
	state, err := engine.Step(context.Background(), Answer{Text: "accept"})
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != AwaitingApproval {
		t.Fatalf("a plan with other evidence than accepted ran without review: %s", state.Stage)
	}
}

func TestEvidenceChangeLinesFlagWeakerEvidence(t *testing.T) {
	current := []EvidenceItem{
		{ID: "E1", Check: Check{Argv: []string{"go", "test", "./..."}}, Covers: "all tests"},
		{ID: "E2", Check: Check{Argv: []string{"make", "lint"}}, Covers: "lint"},
	}
	proposed := []EvidenceItem{
		{ID: "E1", Check: Check{Argv: []string{"go", "test", "-run", "TestA", "./..."}}, Covers: "all tests"},
		{ID: "E3", Check: Check{Argv: []string{"make", "build"}}, Covers: "build"},
	}
	got := strings.Join(EvidenceChangeLines(current, proposed), "\n")
	for _, want := range []string{"~ changes E1", "runs only part of the tests", "+ adds E3", "- removes E2", "drops a check"} {
		if !strings.Contains(got, want) {
			t.Errorf("lines lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(strings.Split(got, "\n")[1], "WEAKER") {
		t.Errorf("an added check is not weaker:\n%s", got)
	}
}

func TestEvidenceChangeOnlyWhenEvidenceFails(t *testing.T) {
	change := EvidenceChange{Why: "w", StillProves: "p", Evidence: []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify"}}, Status: "valid", Expect: ExpectPass}}}
	state := State{Evidence: Evidence{Items: []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify"}}}}}}
	if err := ValidateEvidenceChange(context.Background(), acceptAllChecks{}, state, change); err == nil || !strings.Contains(err.Error(), "no evidence check is failing") {
		t.Fatalf("change without failing evidence: %v", err)
	}
	state.Failures = []Failure{{Source: "E1", Status: CheckFailed}}
	if err := ValidateEvidenceChange(context.Background(), acceptAllChecks{}, state, change); err != nil {
		t.Fatal(err)
	}
	for answer, want := range map[string]string{"accept": EvidenceAccept, " Keep. ": EvidenceKeep, "use go test ./pkg instead": ""} {
		if got := EvidenceDecision(answer); got != want {
			t.Errorf("EvidenceDecision(%q) = %q, want %q", answer, got, want)
		}
	}
}
