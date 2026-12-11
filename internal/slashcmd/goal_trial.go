package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
)

const (
	goalTryCheckTool = "TryCheck"
	// goalTriesPerID is how many different forms of one check planning runs.
	// Without a cap, shell checks would make TryCheck a general shell.
	goalTriesPerID = 3
	// goalTryCalls caps TryCheck over all IDs of one planning step.
	goalTryCalls = 15
	// goalTrialTimeout bounds one trial and goalTrialBudget all trials of a
	// planning step. A check that needs longer is left to the run before the
	// first task.
	goalTrialTimeout  = 5 * time.Minute
	goalTrialBudget   = 10 * time.Minute
	goalTrialTailSize = 6000
)

// goalTrials runs the checks a planner considers, with the sandbox and
// grading the harness later uses, and remembers every result of one planning
// step. The planner reaches it through TryCheck; plan validation runs the
// evidence the planner did not try.
type goalTrials struct {
	registry *tools.Registry

	mu      sync.Mutex
	left    time.Duration
	calls   int
	tries   map[string]int
	results map[string]*goal.Trial
}

func newGoalTrials(registry *tools.Registry) *goalTrials {
	return &goalTrials{registry: registry, left: goalTrialBudget, tries: map[string]int{}, results: map[string]*goal.Trial{}}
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

// tool is the planner's TryCheck.
func (t *goalTrials) tool() tools.Tool {
	return tools.Tool{Definition: llm.ToolDefinition{
		Name: goalTryCheckTool,
		Description: fmt.Sprintf("Run one check you plan to use, exactly as the harness will, and return its graded status and output. Use it on evidence that can run now, to see that it fails for the right reason (the new behavior is missing, not a typo or wrong path) or passes as a guard. "+
			"It is not a shell: do not explore, build or debug with it. Each ID gets %d different forms; repeating the same check returns the same result.", goalTriesPerID),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":              map[string]any{"type": "string", "description": "The evidence ID or task ref the check is for, such as E1."},
				"argv":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "The executable and its arguments."},
				"shell":           map[string]any{"type": "string", "description": "A shell line instead of argv, only when a pipeline or redirection is essential."},
				"timeout_seconds": map[string]any{"type": "integer", "description": "As in the check; omit for two minutes."},
			},
			"required":             []string{"id"},
			"additionalProperties": false,
		},
	}, Handler: t.tryCheck}
}

func (t *goalTrials) tryCheck(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		ID             string   `json:"id"`
		Argv           []string `json:"argv"`
		Shell          string   `json:"shell"`
		TimeoutSeconds int      `json:"timeout_seconds"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return "", err
	}
	id := goalTrialID(input.ID)
	if id == "" {
		return "", fmt.Errorf("id is required: the evidence ID or task ref the check is for")
	}
	check := goal.Check{Argv: input.Argv, Shell: input.Shell, TimeoutSeconds: input.TimeoutSeconds}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.calls >= goalTryCalls {
		return "", fmt.Errorf("all %d TryCheck calls of this plan are used; return the plan with what you know", goalTryCalls)
	}
	t.calls++
	trial, err := t.run(ctx, id, check)
	if err != nil {
		return "", err
	}
	trial.Seen = true
	if trial.Untested {
		return fmt.Sprintf("%s `%s`: too slow to finish while planning. You may still use it; the harness runs it before the first task.", id, check.Label()), nil
	}
	outcome := trial.Outcome
	text := fmt.Sprintf("%s `%s`: %s — %s\nOther forms left for %s: %d.", id, check.Label(), outcome.Status, outcome.Reason, id, max(0, goalTriesPerID-t.tries[id]))
	if outcome.Tail != "" {
		text += "\nOutput:\n" + outcome.Tail
	}
	return text, nil
}
