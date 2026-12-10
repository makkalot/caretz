package goal

import (
	"strings"
	"testing"
)

// A replan that keeps T2 and adds T3 numbers its own tasks: earlier
// plans' tasks do not count, and closed ones move the position on.
func TestPlanPositionCountsTheCurrentPlanOnly(t *testing.T) {
	s := State{ID: "goal-t", PlanVersion: 2, PlanTasks: []string{"goal-t-T2", "goal-t-T3", "goal-t-T4"}, Tasks: []Task{
		{ID: "goal-t-T1", Title: "old", Status: TaskDone},
		{ID: "goal-t-T2", Title: "kept", Status: TaskDone},
		{ID: "goal-t-T3", Title: "write the test", Kind: KindCheck, Status: TaskPending},
		{ID: "goal-t-T4", Title: "fix it", Status: TaskPending},
	}}
	if n, total, ok := s.PlanPosition("goal-t-T3"); n != 2 || total != 3 || !ok {
		t.Fatalf("T3 = %d/%d, %v", n, total, ok)
	}
	if _, _, ok := s.PlanPosition("goal-t-T1"); ok {
		t.Fatal("T1 is not in plan v2")
	}
	want := "goal plan v2: 2 tasks to run (1 of 3 already closed)\n  • T3 [check] write the test\n  • T4 [work] fix it"
	if got := PlanProgress(s); got != want {
		t.Fatalf("PlanProgress =\n%s\nwant\n%s", got, want)
	}
}

// Each pause names who asked and where the answer goes, and "goes to"
// follows the same rule the reducer applies to the answer.
func TestQuestionRouteNamesWhoAskedAndWhereTheAnswerGoes(t *testing.T) {
	tasks := []Task{{ID: "goal-t-T3", Title: "export rows", Status: TaskPending}}
	for name, tc := range map[string]struct {
		state       State
		asker, next string
	}{
		"blocked worker": {
			State{ID: "goal-t", Stage: AwaitingInput, PausedFrom: Working, Tasks: tasks, QuestionFrom: AskerWorker, QuestionTask: "goal-t-T3"},
			"the worker of task T3 (export rows)", "the worker of task T3, which reruns the task with it",
		},
		"planner question": {
			State{ID: "goal-t", Stage: AwaitingInput, PausedFrom: Planning, Tasks: tasks, QuestionFrom: AskerPlanner},
			"the planner", "the planner, which makes a new plan with it",
		},
		"changed evidence": {
			State{ID: "goal-t", Stage: AwaitingInput, PausedFrom: Verifying, Tasks: tasks, QuestionFrom: AskerHarness, TamperedEvidence: []string{"E1 a.sh (modified)"}},
			"the goal harness", "the goal harness: the changed files become the new baseline, then final verification reruns",
		},
		"repeated failures": {
			State{ID: "goal-t", Stage: AwaitingInput, PausedFrom: Replanning, Tasks: tasks, QuestionFrom: AskerHarness},
			"the goal harness", "the planner, which revises the remaining tasks with it",
		},
		"older pause": {
			State{ID: "goal-t", Stage: AwaitingInput, PausedFrom: Working, Tasks: tasks},
			"", "the next worker, which gets your answer in its prompt",
		},
	} {
		t.Run(name, func(t *testing.T) {
			asker, next := QuestionRoute(tc.state)
			if asker != tc.asker || next != tc.next {
				t.Fatalf("route = %q, %q; want %q, %q", asker, next, tc.asker, tc.next)
			}
			lines := QuestionRouteLines(tc.state)
			if strings.Contains(lines, "Asked by") != (tc.asker != "") {
				t.Fatalf("lines = %q", lines)
			}
		})
	}
}
