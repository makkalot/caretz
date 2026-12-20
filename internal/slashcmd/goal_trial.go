package slashcmd

import (
	"context"
	"fmt"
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
// runs in the sandbox investigators use (see goalInvestigatorTools): the
// workspace is writable, because test suites write fixtures, databases and
// caches as they run, and a read-only run fails them for no fault of their
// own. Frozen evidence stays read-only.
type goalTrials struct {
	registry *tools.Registry

	mu      sync.Mutex
	left    time.Duration
	tries   map[string]int
	results map[string]*goal.Trial
}

func newGoalTrials(registry *tools.Registry, protected ...string) *goalTrials {
	return &goalTrials{registry: registry.WithProtectedPaths(protected...).WithoutBackgroundJobs(), left: goalTrialBudget, tries: map[string]int{}, results: map[string]*goal.Trial{}}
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
	trial := &goal.Trial{Outcome: classifyGoalCheckResult(check, result), Untested: cut && result.TimedOut}
	trial.Outcome.Tail = goal.FailureTail(strings.TrimSpace(result.Stdout+"\n"+result.Stderr), goalTrialTailSize)
	t.results[key] = trial
	return trial, nil
}

func goalTrialID(id string) string { return strings.ToUpper(strings.TrimSpace(id)) }
