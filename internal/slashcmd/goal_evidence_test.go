package slashcmd

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/lib/eventing"
)

// evidenceChangeSession starts a goal whose evidence `verify` fails, after
// which the planner proposes `verify --new` instead. Accepting runs an
// evidence revision; any other planner call plans one more task.
func evidenceChangeSession(t *testing.T) *agent.AgentSession {
	t.Helper()
	provider := &goalMockProvider{plan: func(call int, prompt string) string {
		switch {
		case call == 1:
			return `{"plan_summary":"Implement it, then verify.","goal_criteria":["Goal works"],"evidence":[{"id":"E1","check":{"argv":["verify"]},"covers":"legacy suite","status":"valid"}],"ops":[{"op":"add","ref":"task","kind":"work","title":"task 1","next_action":"implement","validation":["works"],"check":{"shell":"true # task 1"}}]}`
		case strings.Contains(prompt, "accepted the planner's evidence change"):
			return `{"plan_summary":"Verify with the new suite.","evidence":[{"id":"E1","check":{"argv":["verify","--new"]},"covers":"new suite","status":"valid"}],"ops":[{"op":"add","ref":"next","kind":"work","title":"task 2","next_action":"finish","validation":["works"],"check":{"shell":"true # task 2"}}]}`
		case strings.Contains(prompt, "User answer: Keep the approved evidence"):
			return `{"plan_summary":"Fix the legacy path.","ops":[{"op":"add","ref":"next","kind":"work","title":"task 2","next_action":"finish","validation":["works"],"check":{"shell":"true # task 2"}}]}`
		}
		return `{"evidence_change":{"why":"E1 runs the legacy suite, which the issue retires","still_proves":"the new suite covers every criterion","evidence":[{"id":"E1","check":{"argv":["verify","--new"]},"covers":"new suite","status":"valid"}]}}`
	}}
	session := newGoalTestSession(t, t.TempDir(), t.TempDir(), provider)
	legacyRuns := 0
	setGoalRunner(session, func(command string) (string, string, error) {
		switch {
		case command == "'verify'":
			legacyRuns++
			if legacyRuns == 1 {
				return "", "FAIL: legacy suite", fmt.Errorf("exit status 1")
			}
			return "ok", "", nil
		case command == "'verify' '--new'", strings.HasPrefix(command, "true"):
			return "ok", "", nil
		}
		return "", "", fmt.Errorf("unexpected command %q", command)
	})
	if err := session.InstallIntegration(NewGoalIntegration()); err != nil {
		t.Fatal(err)
	}
	return session
}

func TestEvidenceChangeIsDecidedInThePicker(t *testing.T) {
	session := evidenceChangeSession(t)
	defer closeGoalTestSession(t, session)
	ctx := agent.WithPermissionPrompts(context.Background())
	done := make(chan Result, 1)
	go func() {
		result, err := GoalCommand{}.Run(ctx, session, "--yes ship it")
		if err != nil {
			result.Message = "error: " + err.Error()
		}
		done <- result
	}()
	request := waitForGoalPermission(t, session)
	questions, err := eventing.DecodeQuestions(request)
	if err != nil {
		t.Fatal(err)
	}
	options := questions[0].Options
	if len(options) != 3 || options[0].Label != goalEvidenceAccept || !strings.Contains(options[0].Description, "changes E1") || !strings.Contains(questions[0].Question, "legacy suite") {
		t.Fatalf("question = %+v", questions[0])
	}
	answers := eventing.QuestionAnswersMetadata([]eventing.QuestionAnswer{{Selected: []string{goalEvidenceAccept}}})
	if err := session.ResolvePermission(eventing.PermissionResolution{RequestID: request.RequestID, Decision: eventing.PermissionDecisionAllow, Metadata: answers}); err != nil {
		t.Fatal(err)
	}
	result := <-done
	state := mustLoadGoal(t, session)
	if state.Stage != goal.Done || state.Evidence.Items[0].Check.Label() != "verify --new" {
		t.Fatalf("stage %s, evidence %s, result %q", state.Stage, state.Evidence.Items[0].Check.Label(), result.Message)
	}
}

func TestEvidenceChangeWaitsForATextAnswerWithoutAPicker(t *testing.T) {
	session := evidenceChangeSession(t)
	defer closeGoalTestSession(t, session)
	result := runGoalCommand(t, session, GoalCommand{}, "--yes ship it")
	if result.ExitCode != 4 || !strings.Contains(result.Message, "decision on an evidence change") || !strings.Contains(result.Message, "/goal:answer accept") || !strings.Contains(result.Message, "~ changes E1") {
		t.Fatalf("pause = %+v", result)
	}
	ctx := agent.WithPermissionPrompts(context.Background())
	if _, err := (goalIntegration{session: session}).amend(ctx, goalToolCall("GoalAmend", map[string]string{"action": "answer", "text": "accept", "reason": "looks right"})); err == nil || !strings.Contains(err.Error(), "only the user") {
		t.Fatalf("the chat model decided an evidence change: %v", err)
	}
	result = runGoalCommand(t, session, GoalAnswerCommand{}, "keep")
	state := mustLoadGoal(t, session)
	if state.Stage != goal.Done || state.Evidence.Items[0].Check.Label() != "verify" || len(state.RejectedEvidence) != 1 {
		t.Fatalf("after keep: stage %s, evidence %s, rejected %v: %s", state.Stage, state.Evidence.Items[0].Check.Label(), state.RejectedEvidence, result.Message)
	}
}
