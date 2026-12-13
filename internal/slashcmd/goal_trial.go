package slashcmd

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
)

const (
	// goalTriesPerID is how many different forms of one evidence check
	// planning runs, over all the planner's corrections.
	goalTriesPerID = 3
	// goalTrialTimeout bounds one trial and goalTrialBudget all trials of a
	// planning step. A check that needs longer is left to the run before the
	// first task.
	goalTrialTimeout  = 5 * time.Minute
	goalTrialBudget   = 10 * time.Minute
	goalTrialTailSize = 6000
)

// goalTrials runs the evidence of a proposed plan, with the grading the
// harness later uses, and remembers every result of one planning step. It
// runs in a read-only sandbox: nothing changes the workspace before the user
// approves the plan.
type goalTrials struct {
	registry *tools.Registry

	mu      sync.Mutex
	left    time.Duration
	tries   map[string]int
	results map[string]*goal.Trial
}

func newGoalTrials(registry *tools.Registry) *goalTrials {
	return &goalTrials{registry: registry.WithReadOnlyWorkspace(), left: goalTrialBudget, tries: map[string]int{}, results: map[string]*goal.Trial{}}
}

// TryEvidence implements goal.EvidenceTrier.
func (t *goalTrials) TryEvidence(ctx context.Context, id string, check goal.Check) (goal.Trial, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	trial, err := t.run(ctx, id, check)
	if err != nil {
		return goal.Trial{}, err
	}
	result := *trial
	// Validation reports what it finds, so the planner has seen it next time.
	trial.Seen = true
	return result, nil
}

// run returns the result of check, running it unless this planning step
// already did. The caller holds t.mu.
func (t *goalTrials) run(ctx context.Context, id string, check goal.Check) (*goal.Trial, error) {
	command, err := check.Command()
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("%d %s", check.TimeoutSeconds, command)
	if trial := t.results[key]; trial != nil {
		return trial, nil
	}
	id = goalTrialID(id)
	if t.tries[id] >= goalTriesPerID {
		return nil, fmt.Errorf("%s was already tried in %d forms; use one you tried, let a check task write it (written_by), or set needs_human", id, goalTriesPerID)
	}
	limit := min(goalTrialTimeout, t.left)
	if limit < time.Second {
		trial := &goal.Trial{Untested: true}
		t.results[key] = trial
		return trial, nil
	}
	timeout := time.Duration(check.TimeoutSeconds) * time.Second
	if timeout == 0 {
		timeout = sandbox.DefaultTimeoutSeconds * time.Second
	}
	timeout, cut := min(timeout, limit), timeout > limit
	t.tries[id]++
	start := time.Now()
	result, err := runGoalVerificationCommand(ctx, t.registry, check.Label(), command, int(timeout/time.Second))
	t.left -= time.Since(start)
	if err != nil {
		return nil, err
	}
	outcome := classifyGoalCheckResult(check, result)
	// A check that only failed because it writes is not wrong: the run
	// before the first task, which may write, grades it.
	trial := &goal.Trial{Outcome: outcome, Untested: (cut && result.TimedOut) || t.neededWrites(outcome, result)}
	trial.Outcome.Tail = goal.FailureTail(strings.TrimSpace(result.Stdout+"\n"+result.Stderr), goalTrialTailSize)
	t.results[key] = trial
	return trial, nil
}

// neededWrites reports whether a failing trial was refused only writes that
// a normal run of the check may make: in the workspace or a writable root.
func (t *goalTrials) neededWrites(outcome goal.CheckOutcome, result tools.VerificationResult) bool {
	if outcome.Status == goal.CheckPassed {
		return false
	}
	denials := relevantGoalDenials(result.Denials)
	if len(denials) == 0 {
		// Linux reports a write to a read-only mount only in the output.
		return strings.Contains(result.Stdout+"\n"+result.Stderr, "Read-only file system")
	}
	roots := append([]string{t.registry.WorkspaceDir}, t.registry.WritableRoots...)
	for _, denial := range denials {
		switch {
		case denial.Kind == sandbox.DenialFilesystem && goalWithinAny(denial.Target, roots):
		// A refusal that names no path, such as "mkdir: bin: Read-only file
		// system", is a write the read-only mount refused.
		case denial.Kind == sandbox.DenialOS && strings.Contains(strings.ToLower(denial.Target), "read-only file system"):
		default:
			return false
		}
	}
	return true
}

// goalWithinAny reports whether path is under one of roots, also through a
// root's resolved form: the sandbox reports /private/var for /var on macOS.
func goalWithinAny(path string, roots []string) bool {
	within := func(root string) bool {
		rel, err := filepath.Rel(root, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		if within(root) {
			return true
		}
		if resolved, err := filepath.EvalSymlinks(root); err == nil && within(resolved) {
			return true
		}
	}
	return false
}

func goalTrialID(id string) string { return strings.ToUpper(strings.TrimSpace(id)) }
