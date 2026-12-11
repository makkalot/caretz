package goal

import (
	"context"
	"fmt"
	"strings"
)

// trialTailLines caps the output of one trial in a plan rejection.
const trialTailLines = 40

// Trial is one run of proposed evidence while the planner still plans.
type Trial struct {
	Outcome CheckOutcome
	// Seen means the planner already saw this outcome and its output.
	Seen bool
	// Untested means planning had no time to finish the check. The run
	// before the first task grades it instead.
	Untested bool
}

// EvidenceTrier runs a proposed check, or returns the result of an earlier
// run of the same check. id is the evidence the check is proposed for.
type EvidenceTrier interface {
	TryEvidence(ctx context.Context, id string, check Check) (Trial, error)
}

// ValidateTrials runs the new or changed evidence of a valid plan that
// exists already, so a broken check goes back to the planner instead of
// surfacing partway through the goal. A broken check of new behavior fails
// just like a good one, so the planner must have seen why a check fails
// before the plan is accepted. All problems are reported at once, because
// the planner gets few corrections.
func ValidateTrials(ctx context.Context, trier EvidenceTrier, state State, plan Proposal, mode EvidenceMode) error {
	if plan.NeedsHuman {
		return nil
	}
	items := plan.Evidence
	switch {
	case plan.EvidenceChange != nil:
		items = plan.EvidenceChange.Evidence
	case mode == EvidenceLocked:
		return nil
	}
	current := map[string]string{}
	for _, item := range state.Evidence.Items {
		current[item.Check.Key()] = item.Expect
	}
	var problems []string
	for index, item := range items {
		if strings.TrimSpace(item.Check.WrittenBy) != "" || item.Status == "missing" {
			continue
		}
		if expect, ok := current[item.Check.Key()]; ok && expect == item.Expect {
			continue
		}
		name := DefaultString(item.ID, fmt.Sprintf("evidence[%d]", index))
		trial, err := trier.TryEvidence(ctx, name, item.Check)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("evidence %s: %v", name, err))
			continue
		}
		if trial.Untested {
			continue
		}
		problem := trialProblem(item.Expect, trial, !state.productChanged())
		if problem == "" {
			continue
		}
		problem = fmt.Sprintf("evidence %s `%s` %s", name, item.Check.Label(), problem)
		if tail := LastLines(trial.Outcome.Tail, trialTailLines); tail != "" {
			problem += "\nOutput:\n" + tail
		}
		problems = append(problems, problem)
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("the harness ran the proposed evidence:\n- %s", strings.Join(problems, "\n- "))
}

// trialProblem says what the planner must do about a trial, or returns "".
// Once work has started, expect no longer says how a check ends now.
func trialProblem(expect string, trial Trial, beforeWork bool) string {
	outcome := trial.Outcome
	if outcome.Status == CheckInvalid {
		return "cannot run as written (" + outcome.Reason + "); fix the check"
	}
	if beforeWork {
		if mismatch := baselineMismatch(expect, outcome.Status); mismatch != "" {
			fix := `make it test the new behavior, or set expect "pass" if it only guards what already works`
			if expect == ExpectPass {
				fix = `fix the check if it is wrong, set expect "fail" if the goal must make it pass, or narrow it to what works today`
			}
			return mismatch + " (" + outcome.Reason + "); " + fix
		}
	}
	switch {
	case trial.Seen, outcome.Status == CheckPassed && !outcome.Suspect:
		return ""
	case outcome.Status == CheckEnvBlocked:
		return "was blocked by the sandbox (" + outcome.Reason + "); return it unchanged if the goal needs that access, and the user is asked before the work starts"
	case outcome.Status == CheckPassed:
		return "needs a look: " + outcome.Reason + "; return it unchanged if that is harmless, otherwise fix the check"
	}
	return "fails (" + outcome.Reason + "); return it unchanged if it fails only because the work is not done yet, otherwise fix the check"
}
