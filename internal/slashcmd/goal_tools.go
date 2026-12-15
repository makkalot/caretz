package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

const (
	GoalIntegrationName = "goal"
	// GoalAmendCapability is the permission a GoalAmend call asks the user
	// for. It is never granted for the session: each change is approved on
	// its own.
	GoalAmendCapability = "goal_amend"
)

// GoalAmend text is read in full before approval. A plan or evidence change
// may need room, but no single line may become a wall of text.
const (
	goalAmendMaxText = 4000
	goalAmendMaxLine = 300
)

// goalAmendReadable refuses text the user could not read at a glance: one
// long paragraph instead of a decision line and short bullets.
func goalAmendReadable(text string) error {
	shape := "Shape it as the decision in one line, then one point per \"- \" bullet"
	if n := len([]rune(text)); n > goalAmendMaxText {
		return fmt.Errorf("text is %d characters, %d over the %d limit; the user reads all of it to approve. %s, and put background in your chat reply", n, n-goalAmendMaxText, goalAmendMaxText, shape)
	}
	for i, line := range strings.Split(text, "\n") {
		if n := len([]rune(line)); n > goalAmendMaxLine {
			return fmt.Errorf("line %d is %d characters; lines over %d are hard to read in the approval prompt. %s", i+1, n, goalAmendMaxLine, shape)
		}
	}
	return nil
}

// goalToolNames are the goal tools, deferred until the session has a goal.
var goalToolNames = []string{"GoalStatus", "GoalReport", "GoalRunCheck", "GoalAmend"}

// NewGoalIntegration gives a top-level session's model tools to inspect a
// goal and propose changes to it. The tools are deferred: requests carry
// only the fixed SessionTool, and the model learns about them from a notice
// once the session has a goal. Goal roles never get them: workers drop
// session tools and the other roles run with a fixed tool list.
func NewGoalIntegration() sessiontools.Factory {
	return func(gateway sessiontools.SessionEventGateway) (sessiontools.Integration, error) {
		session, ok := gateway.(*agent.AgentSession)
		if !ok {
			return nil, fmt.Errorf("goal tools need an agent session, got %T", gateway)
		}
		return goalIntegration{session: session}, nil
	}
}

type goalIntegration struct{ session *agent.AgentSession }

func (goalIntegration) Name() string                { return GoalIntegrationName }
func (goalIntegration) Start(context.Context) error { return nil }
func (goalIntegration) Close() error                { return nil }

func (g goalIntegration) Tools() []tools.Tool {
	object := func(properties map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	return []tools.Tool{
		{Definition: llm.ToolDefinition{
			Name:        "GoalStatus",
			Description: "Show this session's /goal: its stage, any pending question, every failing check with its full output, and the slash commands that move it on. Use it when the user asks about a goal or why it stopped. You cannot run those commands (resume, retry, approve, stop): tell the user the exact one the status names, and never offer to run them yourself.",
			Parameters:  object(map[string]any{}),
		}, Handler: g.status, Deferred: true},
		{Definition: llm.ToolDefinition{
			Name:        "GoalReport",
			Description: "List what this session's /goal decided without the user (it ran with --yes or --auto): plans it approved itself and replans with the tasks they dropped, planner questions answered with their defaults, evidence changes it accepted with why, what they no longer prove and WEAKER marks, questions it did not stop to ask, and how the evidence now differs from the first approved plan. Use it when the user asks what changed without them or whether anything suspicious happened.",
			Parameters:  object(map[string]any{}),
		}, Handler: g.report, Deferred: true},
		{Definition: llm.ToolDefinition{
			Name:        "GoalRunCheck",
			Description: "Rerun one check of a paused or finished goal and return its graded result and output, to test a theory about why it fails. It does not change the goal. target is a task ID such as T9 or an evidence ID such as E1.",
			Parameters:  object(map[string]any{"target": map[string]any{"type": "string"}}, "target"),
		}, Handler: g.runCheck, Deferred: true},
		{Definition: llm.ToolDefinition{
			Name: "GoalAmend",
			Description: "Propose a change to a paused goal. The user sees the exact text and approves or denies it; nothing changes without approval. " +
				"action \"answer\" records an answer to the pending question; the goal stays paused until the user runs /goal:resume. " +
				"action \"edit_evidence\" asks the planner to revise the goal's checks; the user then reviews the new plan with /goal:approve. " +
				"Pauses on changed evidence files or on sandbox refusals cannot be amended here: explain them and suggest the slash command to the user instead.",
			Parameters: object(map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"answer", "edit_evidence"}},
				"text":   map[string]any{"type": "string", "description": fmt.Sprintf("The answer, or the evidence change, exactly as it should be recorded. The user reads all of it to approve: first line is the decision, then one point per \"- \" bullet (no line over %d characters, %d in total).", goalAmendMaxLine, goalAmendMaxText)},
				"reason": map[string]any{"type": "string", "description": "One line on why, shown to the user with the request."},
			}, "action", "text", "reason"),
		}, Handler: g.amend, Deferred: true},
	}
}

func (g goalIntegration) status(context.Context, llm.ToolCall) (string, error) {
	state, found, err := loadGoalState(g.session)
	if err != nil || !found {
		if err == nil {
			err = goal.ErrNoGoal
		}
		return "", err
	}
	return goalStatusMessage(state, goalStateFile(g.session)) + "\n\nThe user's next command: " + goalNextCommand(state) + "\n\n" + goal.FailureReport(state), nil
}

func (g goalIntegration) report(context.Context, llm.ToolCall) (string, error) {
	return goalReport(g.session)
}

func (g goalIntegration) runCheck(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		Target string `json:"target"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return "", err
	}
	state, found, err := loadGoalState(g.session)
	if err != nil {
		return "", err
	}
	if !found {
		return "", goal.ErrNoGoal
	}
	if state.Stage.Running() || state.Stage == goal.Planning {
		return "", fmt.Errorf("the goal is %s; rerun checks only while it is paused or finished", state.Stage)
	}
	check, label, err := goalCheckTarget(state, input.Target)
	if err != nil {
		return "", err
	}
	// The session's own registry keeps plan mode: a check the goal runs with
	// write access may only read while the session plans.
	outcome, err := runAndClassifyGoalCheck(ctx, g.session.ToolRegistry(), check)
	if err != nil {
		return "", err
	}
	result := fmt.Sprintf("%s `%s`: %s — %s\nThe goal did not change.", label, check.Label(), outcome.Status, outcome.Reason)
	if tail := strings.TrimSpace(outcome.Tail); tail != "" {
		result += "\nOutput:\n" + tail
	}
	return result, nil
}

// goalCheckTarget finds the check of a task or evidence item by ID.
func goalCheckTarget(state goal.State, target string) (goal.Check, string, error) {
	target = strings.TrimSpace(target)
	if id := state.TaskID(target); id != "" {
		task := state.Tasks[state.TaskIndex(id)]
		if task.Check.Empty() {
			return goal.Check{}, "", fmt.Errorf("task %s has no check", target)
		}
		return task.Check, state.ShortTaskID(id), nil
	}
	for _, item := range state.Evidence.Items {
		if strings.EqualFold(item.ID, target) {
			return item.Check, item.ID, nil
		}
	}
	return goal.Check{}, "", fmt.Errorf("no task or evidence item %q; GoalStatus lists them", target)
}

func (g goalIntegration) amend(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		Action string `json:"action"`
		Text   string `json:"text"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return "", err
	}
	input.Text = strings.TrimSpace(input.Text)
	if input.Text == "" {
		return "", fmt.Errorf("text is empty")
	}
	// The user approves the exact text, so it has to be easy to read.
	if err := goalAmendReadable(input.Text); err != nil {
		return "", err
	}
	state, found, err := loadGoalState(g.session)
	if err != nil {
		return "", err
	}
	if !found {
		return "", goal.ErrNoGoal
	}
	if err := goalAmendAllowed(state); err != nil {
		return "", err
	}
	var command string
	switch input.Action {
	case "answer":
		if state.Stage != goal.AwaitingInput {
			return "", fmt.Errorf("the goal is %s, not awaiting an answer, so there is nothing to amend; only the user can move it on: %s", state.Stage, goalNextCommand(state))
		}
		_, next := goal.QuestionRoute(state)
		command = "record this answer for " + next + "; it resumes when you run /goal:resume"
	case "edit_evidence":
		command = "ask the planner to revise the goal's checks; you review the new plan with /goal:approve"
	default:
		return "", fmt.Errorf("action must be answer or edit_evidence")
	}
	if !tools.PermissionRequesterAvailable(ctx) && !agent.PermissionPromptsAvailable(ctx) {
		return "", fmt.Errorf("no one can approve a goal change here; suggest the slash command to the user instead")
	}
	resolution, err := g.session.AskPermission(ctx, eventing.PermissionRequest{
		ToolName:       call.Name,
		ToolCallID:     call.ID,
		Capability:     GoalAmendCapability,
		Target:         "goal " + state.ShortID(),
		Command:        command,
		Reason:         input.Reason,
		Preview:        input.Text,
		NoSessionGrant: true,
	})
	if err != nil {
		return "", err
	}
	if resolution.Decision != eventing.PermissionDecisionAllow {
		return "The user declined the change; the goal is unchanged. Ask what they want instead.", nil
	}
	// The model's turn holds the session while this tool runs.
	ctx = withinModelTurn(ctx)
	if input.Action == "answer" {
		if _, err := newGoalEngine(ctx, g.session).Step(ctx, goal.Answer{Text: input.Text, Defer: true}); err != nil {
			return "", err
		}
		// Said to the user directly, so the next step shows even if the
		// model never replies.
		EmitProgress(ctx, fmt.Sprintf("goal %s: your answer is recorded; run /goal:resume to continue", state.ShortID()))
		return "The user approved; the answer is recorded. Tell the user to run /goal:resume to continue the goal.", nil
	}
	result, err := stepGoal(ctx, g.session, goal.Revise{Edit: goal.Edit{Target: goal.EditEvidence, Text: input.Text}})
	if err != nil {
		return "", err
	}
	return result.Message + "\n\nTell the user to review the revised plan and run /goal:approve.", nil
}

// goalNextCommand is the slash command that moves a goal on from its stage,
// for the model to pass on to the user.
func goalNextCommand(state goal.State) string {
	if state.AnswerAwaitsPlan() {
		return "/goal:resume plans with the recorded answer"
	}
	switch state.Stage {
	case goal.Interrupted:
		return "/goal:resume continues where it stopped"
	case goal.OverBudget:
		return "/goal:resume continues where it stopped with another budget; /goal:retry [feedback] plans the remaining work again"
	case goal.Stopped, goal.Stalled, goal.Done:
		return "/goal:retry [feedback] plans the remaining work again (/goal:resume does not apply)"
	case goal.AwaitingApproval:
		return "/goal:approve, or /goal:answer to revise the plan"
	case goal.AwaitingInput:
		return "/goal:answer <answer>"
	case goal.Working, goal.Verifying, goal.Replanning, goal.Planning:
		return "it is running; wait, or the user presses Esc to interrupt it"
	}
	return "/goal:status"
}

// goalAmendAllowed refuses pauses only the user may resolve: accepting
// changed evidence makes it the new baseline, and a sandbox refusal is
// unblocked by granting access, which the model must never ask for.
func goalAmendAllowed(state goal.State) error {
	switch {
	case len(state.TamperedEvidence) > 0:
		return fmt.Errorf("evidence files changed after they were frozen; only the user can accept that with /goal:answer. Show them the diff and the files listed by GoalStatus")
	case state.Stage == goal.AwaitingInput && state.PendingEvidence != nil:
		return fmt.Errorf("the planner proposed an evidence change; only the user can decide with /goal:answer accept, keep, or their own change. Explain the change and what it would stop proving")
	case state.AwaitingBudget():
		return fmt.Errorf("the goal ran out of budget; only the user can grant another with /goal:answer continue, or end it with /goal:answer stop. Report what the goal spent and how far it got")
	case state.Stage == goal.AwaitingInput && len(state.Blocked) > 0:
		return fmt.Errorf("the sandbox blocked a check; only the user can resolve that (grant access and /goal:answer, or /goal:evidence --edit). Explain what was refused and suggest the command")
	}
	return nil
}
