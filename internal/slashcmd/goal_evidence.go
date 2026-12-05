package slashcmd

import (
	"context"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
	"github.com/makkalot/caretz/lib/eventing"
)

const (
	goalEvidenceAccept = "Accept"
	goalEvidenceKeep   = "Keep current evidence"
	goalEvidenceStop   = "Stop the goal"
)

// goalEvidenceQuestion puts the planner's evidence change to the user as one
// multiple-choice question. The picker shows text on one line, so the
// item-by-item changes go into the Accept option.
func goalEvidenceQuestion(state goal.State, change goal.EvidenceChange) eventing.Question {
	lines := goal.EvidenceChangeLines(state.Evidence.Items, change.Evidence)
	weaker := false
	for _, line := range lines {
		weaker = weaker || strings.Contains(line, "WEAKER")
	}
	text := "The planner wants to change the approved evidence, which it may not do on its own. Why: " + change.Why + " After the change the evidence proves: " + change.StillProves
	if strings.TrimSpace(change.Gaps) != "" {
		text += " It no longer proves: " + change.Gaps
	}
	return eventing.Question{
		Header:   "Evidence",
		Question: text,
		Options: []eventing.QuestionOption{
			// A change that may prove less is never the recommendation.
			{Label: goalEvidenceAccept, Description: goal.Compact(strings.Join(lines, "; "), 400), Recommended: !weaker},
			{Label: goalEvidenceKeep, Description: "The planner works within the approved evidence and cannot propose this change again."},
			{Label: goalEvidenceStop, Description: "End the run; /goal:retry starts it again later."},
		},
	}
}

// askGoalEvidence shows a pending evidence change in the question picker and
// returns the engine input for the user's choice. It returns nil when no one
// can answer here, as in ACP or prompt mode, or the user dismissed the
// picker: the goal then stays paused and the text answers in its status
// message still work.
func askGoalEvidence(ctx context.Context, session *agent.AgentSession, state goal.State) (goal.Input, error) {
	if state.Stage != goal.AwaitingInput || state.PendingEvidence == nil || !agent.PermissionPromptsAvailable(ctx) {
		return nil, nil
	}
	change := *state.PendingEvidence
	for _, line := range goal.EvidenceChangeLines(state.Evidence.Items, change.Evidence) {
		EmitProgress(ctx, "goal evidence change "+line)
	}
	resolution, err := session.AskQuestions(ctx, "GoalEvidence", []eventing.Question{goalEvidenceQuestion(state, change)})
	if err != nil || resolution.Decision != eventing.PermissionDecisionAllow {
		return nil, err
	}
	answers, err := eventing.DecodeQuestionAnswers(resolution)
	if err != nil || len(answers) == 0 {
		return nil, nil
	}
	if own := strings.TrimSpace(answers[0].Other); own != "" {
		return goal.Answer{Text: own}, nil
	}
	if len(answers[0].Selected) == 0 {
		return nil, nil
	}
	switch answers[0].Selected[0] {
	case goalEvidenceAccept:
		return goal.Answer{Text: goal.EvidenceAccept}, nil
	case goalEvidenceKeep:
		return goal.Answer{Text: goal.EvidenceKeep}, nil
	case goalEvidenceStop:
		return goal.Stop{}, nil
	}
	return nil, nil
}
