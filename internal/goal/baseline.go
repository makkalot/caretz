package goal

import (
	"context"
	"fmt"
	"strings"
)

// Evidence runs once before the work it grades, so a check that cannot show
// the work was done, or a project that was already broken, surfaces before
// any worker spends a turn. Evidence of new behavior (ExpectFail) must fail
// then; a guard of what works today (ExpectPass) must pass. Evidence that
// exists at approval runs before the first task; evidence a check task
// writes runs when that task's check passes, and fails the task otherwise.

// productChanged reports whether a worker has started on the product. A
// baseline taken after that no longer shows the state before the work.
func (s State) productChanged() bool {
	for _, task := range s.Tasks {
		if DefaultString(task.Kind, KindWork) == KindWork && task.Attempts > 0 {
			return true
		}
	}
	return false
}

// baselineDue lists the evidence that exists already and has not run before
// the work, while no worker has changed the product.
func (s State) baselineDue() []EvidenceItem {
	if s.productChanged() {
		return nil
	}
	var due []EvidenceItem
	for _, item := range s.Evidence.Items {
		if item.Baseline == nil && strings.TrimSpace(item.Check.WrittenBy) == "" {
			due = append(due, item)
		}
	}
	return due
}

// baselineMismatch explains a baseline status that contradicts expect, or
// returns "". Evidence without expect, from older goals, never mismatches.
func baselineMismatch(expect, status string) string {
	switch {
	case expect == ExpectFail && status == CheckPassed:
		return "already passes before any work, so it cannot show the goal was done"
	case expect == ExpectPass && status == CheckFailed:
		return "should pass before the work but already fails"
	}
	return ""
}

// baselineRun is the outcome of running evidence before the work.
type baselineRun struct {
	// results holds every check that ran, by evidence ID.
	results map[string]Baseline
	// blocked lists checks the sandbox refused; they run again after the
	// user answers, so they have no result.
	blocked []Failure
	// problems lists evidence that cannot run, or did not end as expected.
	problems []Failure
}

func (e *Engine) runBaseline(ctx context.Context, items []EvidenceItem) (baselineRun, error) {
	run := baselineRun{results: map[string]Baseline{}}
	for _, item := range items {
		outcome, err := e.Exec.RunCheck(ctx, item.Check)
		if err != nil {
			return run, err
		}
		failure := Failure{Source: item.ID, Check: item.Check.Label(), Key: item.Check.Key(), Status: outcome.Status, Reason: outcome.Reason, Tail: outcome.Tail}
		if outcome.Status == CheckEnvBlocked {
			run.blocked = append(run.blocked, failure)
			continue
		}
		run.results[item.ID] = Baseline{Status: outcome.Status, Reason: Compact(outcome.Reason, 300), Tail: outcome.Tail}
		if outcome.Status == CheckInvalid {
			failure.Reason = "cannot run as written: " + outcome.Reason
			run.problems = append(run.problems, failure)
		} else if mismatch := baselineMismatch(item.Expect, outcome.Status); mismatch != "" {
			failure.Reason = mismatch + " (" + outcome.Reason + ")"
			run.problems = append(run.problems, failure)
		}
	}
	return run, nil
}

// baseline runs the evidence that exists before the first task and pauses
// when any of it is blocked, broken, or does not end as expected.
func (e *Engine) baseline(ctx context.Context, items []EvidenceItem) error {
	e.notify(ctx, fmt.Sprintf("goal baseline: running %d evidence checks before the work", len(items)))
	run, err := e.runBaseline(ctx, items)
	if err != nil {
		return err
	}
	if len(run.results) > 0 {
		if err := e.emit(EventBaselineChecked, BaselineSummary(run.results), "", BaselineData{Results: run.results}); err != nil {
			return err
		}
	}
	if len(run.blocked) > 0 {
		return e.pauseBlocked("The evidence check before the work was blocked by the environment, which work cannot fix:\n- "+strings.Join(FailureLines(run.blocked), "\n- ")+"\n"+blockedTails(run.blocked)+"\nGrant the access (for example in the sandbox settings) and answer to rerun it, or revise the evidence with /goal:evidence --edit.", run.blocked)
	}
	if len(run.problems) > 0 {
		return e.pause(AskerHarness, BaselineQuestion(run.problems), nil, nil)
	}
	return nil
}

// checkWrittenEvidence runs the evidence a check task wrote, once its own
// check passed and before a worker changes the product. Evidence that does
// not end as expected fails the check task, which then retries with the
// output: a test of new behavior that already passes does not test it.
func (e *Engine) checkWrittenEvidence(ctx context.Context, task Task, passed CheckOutcome) (CheckOutcome, map[string]Baseline, error) {
	if e.state.productChanged() {
		return passed, nil, nil
	}
	var items []EvidenceItem
	for _, item := range e.state.Evidence.Items {
		if item.Check.WrittenBy == task.ID {
			items = append(items, item)
		}
	}
	if len(items) == 0 {
		return passed, nil, nil
	}
	run, err := e.runBaseline(ctx, items)
	if err != nil {
		return passed, nil, err
	}
	written := func(failure Failure, status, reason string) CheckOutcome {
		return CheckOutcome{Status: status, Reason: fmt.Sprintf("evidence %s `%s` written by this task %s", failure.Source, failure.Check, reason), Tail: failure.Tail}
	}
	switch {
	case len(run.blocked) > 0:
		return written(run.blocked[0], CheckEnvBlocked, "was blocked: "+run.blocked[0].Reason), run.results, nil
	case len(run.problems) > 0:
		problem := run.problems[0]
		status := CheckFailed
		if problem.Status == CheckInvalid {
			status = CheckInvalid
		}
		return written(problem, status, problem.Reason), run.results, nil
	}
	return passed, run.results, nil
}

// BaselineSummary is a one-line summary of baseline results.
func BaselineSummary(results map[string]Baseline) string {
	parts := make([]string, 0, len(results))
	for _, id := range sortedKeys(results) {
		parts = append(parts, id+" "+results[id].Status)
	}
	return "Before the work: " + strings.Join(parts, ", ")
}

// BaselineQuestion asks the user about evidence that did not end as
// expected before the work.
func BaselineQuestion(problems []Failure) string {
	var b strings.Builder
	b.WriteString("Before any work, the evidence did not behave as the plan expects:\n")
	for _, problem := range problems {
		fmt.Fprintf(&b, "- %s `%s`: %s\n", problem.Source, problem.Check, problem.Reason)
	}
	for _, problem := range problems {
		if tail := LastLines(problem.Tail, blockedTailLines); tail != "" {
			fmt.Fprintf(&b, "Output of %s (last lines):\n%s\n", problem.Source, tail)
		}
	}
	b.WriteString("Answer to continue with this evidence anyway, or revise it with /goal:evidence --edit.")
	return b.String()
}

// baselineNote describes what an evidence check did before the work, for
// the reviewer and judge, or returns "".
func baselineNote(item EvidenceItem) string {
	if item.Baseline == nil {
		return ""
	}
	note := "before the work: " + item.Baseline.Status
	if item.Expect != "" {
		note += " (expected to " + item.Expect + ")"
	}
	return note
}
