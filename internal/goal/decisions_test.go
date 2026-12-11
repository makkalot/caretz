package goal

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

func unattended() Start {
	in := start(true)
	in.Created.Unattended = true
	return in
}

// unattendedEvidenceGoal runs an --auto goal whose evidence E1 passes before
// the work and fails at verification, after which the planner proposes
// narrowing E1 and returns revision once the change is accepted.
func unattendedEvidenceGoal(t *testing.T, revision Proposal) (State, *memoryStore, *fakeRoles) {
	t.Helper()
	change := EvidenceChange{
		Why:         "E1 runs the legacy suite, which the issue retires",
		StillProves: "the new suite covers every criterion",
		Gaps:        "the legacy importer",
		Evidence:    []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify", "-run", "TestNew"}}, Covers: "new suite", Status: "valid", Expect: ExpectPass}},
	}
	if revision.Evidence == nil {
		revision.Evidence = change.Evidence
	}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), {EvidenceChange: &change}, revision}, verdicts: []Verdict{done}}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{
		Check{Argv: []string{"verify"}}.Key(): {{Status: CheckPassed, Reason: "exit 0"}, {Status: CheckFailed, Reason: "exit 1: legacy suite"}},
	}}
	engine, store, _ := newTestEngine(roles, exec)
	state, err := engine.Step(context.Background(), unattended())
	if err != nil {
		t.Fatal(err)
	}
	return state, store, roles
}

func TestUnattendedGoalAcceptsEvidenceChangesAndReportsThem(t *testing.T) {
	state, store, roles := unattendedEvidenceGoal(t, Proposal{PlanSummary: "verify with the new suite", Ops: []PlanOp{addOp("b", "check-2")}})
	if state.Stage != Done || state.Evidence.Items[0].Check.Label() != "verify -run TestNew" {
		t.Fatalf("stage %s, evidence %s, question %q", state.Stage, state.Evidence.Items[0].Check.Label(), state.Question)
	}
	if last := roles.requests[len(roles.requests)-1]; last.Mode != EvidenceRevision {
		t.Fatalf("the accepted change did not run as an evidence revision: %+v", last)
	}
	if changes, weaker := state.AutoEvidenceChanges(); changes != 1 || weaker != 1 {
		t.Fatalf("evidence changes %d, weaker %d", changes, weaker)
	}
	report := DecisionReport(state)
	for _, want := range []string{
		"### Decided without you (--auto)",
		"pass 1 · plan: Approved plan v1: approved by --auto",
		"evidence: Accepted the planner's evidence change — WEAKER",
		"why: E1 runs the legacy suite",
		"no longer proves: the legacy importer",
		"runs only part of the tests",
		"plan: Approved plan v2: revised around the evidence change --auto accepted",
		"**Evidence now vs. the first approved plan**",
		"~ changes E1: `verify` → `verify -run TestNew`",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if summary := DecisionSummary(state); !strings.Contains(summary, "(1 evidence change, 1 WEAKER) — /goal:report") {
		t.Errorf("summary = %q", summary)
	}
	if markdown := RenderMarkdown(state, DefaultLimits, time.Now()); !strings.Contains(markdown, "\n# Decided without you (--auto)\n") {
		t.Errorf("state.md lacks the report:\n%s", markdown)
	}
	// The report comes from the events alone.
	replayed, _, err := Replay(store.events)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replayed.Decisions, state.Decisions) || !reflect.DeepEqual(replayed.StartEvidence, state.StartEvidence) {
		t.Fatalf("replay differs:\n%+v\n%+v", replayed.Decisions, state.Decisions)
	}
}

func TestUnattendedGoalRunsARevisionThatDepartsFromTheChangeAndSaysSo(t *testing.T) {
	other := []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify", "--other"}}, Covers: "other", Status: "valid", Expect: ExpectPass}}
	state, _, _ := unattendedEvidenceGoal(t, Proposal{PlanSummary: "verify differently", Evidence: other, Ops: []PlanOp{addOp("b", "check-2")}})
	if state.Stage != Done {
		t.Fatalf("stage %s, question %q", state.Stage, state.Question)
	}
	report := DecisionReport(state)
	for _, want := range []string{"its evidence departs from the change --auto accepted", "~ changes E1: `verify` → `verify --other`"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestUnattendedGoalAsksAfterTooManyEvidenceChanges(t *testing.T) {
	state := State{Unattended: true, PendingEvidence: &EvidenceChange{}}
	if !state.AutoAcceptsEvidence() {
		t.Fatal("an unattended goal did not accept its first evidence change")
	}
	for range MaxAutoEvidenceChanges {
		state.Decisions = append(state.Decisions, Decision{Kind: DecisionEvidence})
	}
	if state.AutoAcceptsEvidence() {
		t.Fatalf("accepted evidence change %d without the user", MaxAutoEvidenceChanges+1)
	}
	if (State{AutoApprove: true, PendingEvidence: &EvidenceChange{}}).AutoAcceptsEvidence() {
		t.Fatal("--yes accepted an evidence change")
	}
}

func TestUnattendedGoalReplansInsteadOfAskingAboutRepeatedFailures(t *testing.T) {
	check := Check{Shell: "check-1"}.Key()
	var failures []CheckOutcome
	for _, dir := range []string{"VqWIcB", "HPxBFk", "abcDEF", "QwErTy", "zzTopX", "mnOPqr"} {
		failures = append(failures, CheckOutcome{Status: CheckFailed, Reason: "exit 1: FAIL: see /tmp/run." + dir + "/run.log"})
	}
	revise := Proposal{PlanSummary: "another way", Ops: []PlanOp{{Op: OpRevise, ID: "T1", NextAction: "try another way"}}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), revise}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, &fakeExec{outcomes: map[string][]CheckOutcome{check: failures}})
	state, err := engine.Step(context.Background(), unattended())
	if err != nil {
		t.Fatal(err)
	}
	if state.Stage != Done || len(roles.requests) != 3 {
		t.Fatalf("stage %s, plans %d, question %q", state.Stage, len(roles.requests), state.Question)
	}
	if reason := roles.requests[2].Reason; !strings.Contains(reason, "failed again after the planner changed course") || !strings.Contains(reason, "evidence_change") {
		t.Fatalf("the replan was not told why: %q", reason)
	}
	report := DecisionReport(state)
	for _, want := range []string{"did not ask: checks failed again after the planner changed course", "replanned instead of asking you", "plan: Replanned to v3: another way"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

func TestRetryKeepsAnUnattendedGoalUnattendedUnlessAttended(t *testing.T) {
	for _, attended := range []bool{false, true} {
		roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{done}}
		engine, _, _ := newTestEngine(roles, &fakeExec{})
		if state, err := engine.Step(context.Background(), unattended()); err != nil || state.Stage != Done {
			t.Fatalf("first run: %s, %v", state.Stage, err)
		}
		state, err := engine.Step(context.Background(), Retry{Reason: "also export totals", Attended: attended})
		if err != nil {
			t.Fatal(err)
		}
		want := Done
		if attended {
			want = AwaitingApproval
		}
		if state.Stage != want || state.Unattended == attended {
			t.Fatalf("attended %v: stage %s, unattended %v", attended, state.Stage, state.Unattended)
		}
	}
}

func TestApproveOrRetryWithAutoSwitchesAGoalToUnattended(t *testing.T) {
	change := EvidenceChange{Why: "E1 runs the legacy suite", StillProves: "the new suite", Evidence: []EvidenceItem{{ID: "E1", Check: Check{Argv: []string{"verify", "--new"}}, Status: "valid", Expect: ExpectPass}}}
	revision := Proposal{PlanSummary: "new suite", Evidence: change.Evidence, Ops: []PlanOp{addOp("b", "check-2")}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), {EvidenceChange: &change}, revision}, verdicts: []Verdict{done}}
	exec := &fakeExec{outcomes: map[string][]CheckOutcome{
		Check{Argv: []string{"verify"}}.Key(): {{Status: CheckPassed, Reason: "exit 0"}, {Status: CheckFailed, Reason: "exit 1"}},
	}}
	engine, _, _ := newTestEngine(roles, exec)
	if state, err := engine.Step(context.Background(), start(false)); err != nil || state.Stage != AwaitingApproval {
		t.Fatalf("start: %s, %v", state.Stage, err)
	}
	// The evidence change after an --auto approval is accepted, not asked.
	state, err := engine.Step(context.Background(), Approve{Auto: true})
	if err != nil || state.Stage != Done || !state.Unattended || state.Evidence.Items[0].Check.Label() != "verify --new" {
		t.Fatalf("approve --auto: stage %s, unattended %v, %v", state.Stage, state.Unattended, err)
	}
	report := DecisionReport(state)
	for _, want := range []string{"pass 1 · switched: You approved plan v1 and switched the goal to --auto", "evidence: Accepted the planner's evidence change"} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "approved by --auto") {
		t.Errorf("the plan the user approved is reported as approved without them:\n%s", report)
	}

	roles = &fakeRoles{plans: []Proposal{onePlan("check-1"), onePlan("check-2")}, verdicts: []Verdict{done}}
	engine, _, _ = newTestEngine(roles, &fakeExec{})
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	if state, err := engine.Step(context.Background(), Approve{}); err != nil || state.Stage != Done || state.Unattended {
		t.Fatalf("approve: %s, unattended %v, %v", state.Stage, state.Unattended, err)
	}
	if _, err := engine.Step(context.Background(), Retry{Auto: true, Attended: true}); err == nil {
		t.Fatal("retry took --auto and --no-auto together")
	}
	state, err = engine.Step(context.Background(), Retry{Reason: "also totals", Auto: true})
	if err != nil || state.Stage != Done || !state.Unattended {
		t.Fatalf("retry --auto: stage %s, unattended %v, %v", state.Stage, state.Unattended, err)
	}
	if report := DecisionReport(state); !strings.Contains(report, "pass 2 · switched: You retried the goal and switched it to --auto") || !strings.Contains(report, "Approved plan v2: approved by --auto") {
		t.Errorf("retry report:\n%s", report)
	}
}

// When a goal ends, the last judgement's findings are left to the completion
// message's review notes; earlier judgements and /goal:report keep theirs.
func TestCompletionReportLeavesTheLastJudgementsFindingsToTheNotes(t *testing.T) {
	state := State{Decisions: []Decision{
		{Pass: 1, Kind: DecisionJudge, Summary: "Judged the review: 1 accepted, 0 dismissed; goal not done", Details: []string{"F1 accepted: early"}},
		{Pass: 2, Kind: DecisionJudge, Summary: "Judged the review: 0 accepted, 1 dismissed; goal done", Details: []string{"F1 dismissed: late"}},
	}}
	report := CompletionReport(state)
	if !strings.Contains(report, "F1 accepted: early") || strings.Contains(report, "F1 dismissed: late") || !strings.Contains(report, "pass 2 · judge: Judged the review: 0 accepted, 1 dismissed; goal done") {
		t.Fatalf("completion report:\n%s", report)
	}
	if !strings.Contains(DecisionReport(state), "F1 dismissed: late") || len(state.Decisions[1].Details) != 1 {
		t.Fatalf("CompletionReport changed the state's decisions or the full report")
	}
}

// Unattended, the judge accepting one finding and dismissing another is a
// decision the user never saw; the report lists both, and /goal:why traces
// the accepted finding back to its review.
func TestUnattendedGoalReportsTheJudgesFindingDecisions(t *testing.T) {
	review := &Review{Summary: "mostly there", Criteria: []CriterionResult{{Criterion: "works", Status: "unclear"}}, Findings: []Finding{
		{Severity: "major", File: "backup_test.go", Line: 179, Problem: "the backup tests skip without Google credentials"},
		{Severity: "minor", File: "docs.sh", Line: 18, Problem: "stale comment"},
	}}
	notDone := Verdict{Reason: "backup not proven", Decisions: []FindingDecision{{Index: 1, Decision: "accept"}, {Index: 2, Decision: "dismiss", Reason: "cleanup only"}}}
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1"), {PlanSummary: "fix F1", Ops: []PlanOp{addOp("b", "check-2")}}}, verdicts: []Verdict{notDone, done}, review: review}
	engine, store, _ := newTestEngine(roles, &fakeExec{})
	state, err := engine.Step(context.Background(), unattended())
	if err != nil || state.Stage != Done {
		t.Fatalf("stage %s, %v", state.Stage, err)
	}
	report := DecisionReport(state)
	for _, want := range []string{
		"pass 1 · judge: Judged the review: 1 accepted, 1 dismissed; goal not done",
		"F1 [major, proof unproven] backup_test.go:179 accepted: the backup tests skip",
		"F2 [minor] docs.sh:18 dismissed: stale comment — why: cleanup only",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}

	// Stop the replay at the replan: the review failure is open and T2,
	// done after it, may have fixed it.
	var events = store.events
	for i, event := range events {
		if event.Type == EventEscalated {
			events = events[:i+1]
			break
		}
	}
	mid, _, err := Replay(events)
	if err != nil {
		t.Fatal(err)
	}
	mid.Tasks = append(mid.Tasks, Task{ID: mid.ID + "-T9", Status: TaskDone, LastPass: mid.Pass + 1})
	why := FailureReport(mid)
	for _, want := range []string{
		"### Failing checks from the last verification (pass 1)",
		"Done since pass 1: T9.",
		"### Where the review failures come from",
		"The reviewer ran after the checks passed (pass 1, ",
		"- F1 [major, proof unproven] backup_test.go:179: the backup tests skip",
		"  judge: dismiss — cleanup only",
		"Judge: not done — backup not proven",
	} {
		if !strings.Contains(why, want) {
			t.Errorf("/goal:why lacks %q:\n%s", want, why)
		}
	}
}

func TestAttendedGoalDecidesNothingWithoutTheUser(t *testing.T) {
	roles := &fakeRoles{plans: []Proposal{onePlan("check-1")}, verdicts: []Verdict{done}}
	engine, _, _ := newTestEngine(roles, &fakeExec{})
	if _, err := engine.Step(context.Background(), start(false)); err != nil {
		t.Fatal(err)
	}
	state, err := engine.Step(context.Background(), Approve{})
	if err != nil || state.Stage != Done {
		t.Fatalf("stage %s, %v", state.Stage, err)
	}
	if DecisionReport(state) != "" || DecisionSummary(state) != "" || len(state.StartEvidence) != 1 {
		t.Fatalf("decisions %+v, start evidence %+v", state.Decisions, state.StartEvidence)
	}
}
