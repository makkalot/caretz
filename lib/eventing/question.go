package eventing

import (
	"encoding/json"
	"fmt"
	"strings"
)

// PermissionCapabilityQuestion marks a PermissionRequest that asks the user
// multiple-choice questions for the AskUser tool. The questions travel in
// Details under QuestionDetailsKey and the answers come back in the
// resolution's Metadata under QuestionAnswersKey. Allow means answered and
// deny means dismissed.
const PermissionCapabilityQuestion = "question"

const (
	QuestionDetailsKey = "questions"
	QuestionAnswersKey = "answers"
)

// Question is one multiple-choice question the model asks the user. Clients
// always offer a free-text "Other" answer in addition to Options.
type Question struct {
	Header      string           `json:"header"`
	Question    string           `json:"question"`
	MultiSelect bool             `json:"multi_select,omitempty"`
	Options     []QuestionOption `json:"options"`
}

type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

// QuestionAnswer is the user's answer to the Question at the same index.
type QuestionAnswer struct {
	Selected []string `json:"selected,omitempty"`
	// Other is the user's own free-text answer, if they wrote one.
	Other string `json:"other,omitempty"`
}

// QuestionDetails encodes questions for PermissionRequest.Details.
func QuestionDetails(questions []Question) map[string]string {
	data, _ := json.Marshal(questions)
	return map[string]string{QuestionDetailsKey: string(data)}
}

// DecodeQuestions returns the questions a question request asks.
func DecodeQuestions(request PermissionRequest) ([]Question, error) {
	if request.Capability != PermissionCapabilityQuestion {
		return nil, fmt.Errorf("expected capability %s", PermissionCapabilityQuestion)
	}
	var questions []Question
	if err := json.Unmarshal([]byte(request.Details[QuestionDetailsKey]), &questions); err != nil {
		return nil, fmt.Errorf("decode questions: %w", err)
	}
	return questions, nil
}

// QuestionAnswersMetadata encodes answers for PermissionResolution.Metadata.
func QuestionAnswersMetadata(answers []QuestionAnswer) map[string]string {
	data, _ := json.Marshal(answers)
	return map[string]string{QuestionAnswersKey: string(data)}
}

// ValidateQuestionAnswers checks answers against the questions they answer:
// exactly one answer per question, each with a chosen option, its own text,
// or both; every chosen label one of that question's options, chosen once;
// and at most one label for a single-select question.
func ValidateQuestionAnswers(questions []Question, answers []QuestionAnswer) error {
	if len(answers) != len(questions) {
		return fmt.Errorf("got %d answers for %d questions", len(answers), len(questions))
	}
	for i, q := range questions {
		n, answer := i+1, answers[i]
		if len(answer.Selected) == 0 && strings.TrimSpace(answer.Other) == "" {
			return fmt.Errorf("answer %d: choose an option or give your own answer", n)
		}
		if !q.MultiSelect && len(answer.Selected) > 1 {
			return fmt.Errorf("answer %d: question %q takes one option", n, q.Header)
		}
		seen := map[string]bool{}
		for _, label := range answer.Selected {
			if seen[label] {
				return fmt.Errorf("answer %d: option %q chosen twice", n, label)
			}
			seen[label] = true
			if !questionHasOption(q, label) {
				return fmt.Errorf("answer %d: %q is not an option of question %q", n, label, q.Header)
			}
		}
	}
	return nil
}

func questionHasOption(q Question, label string) bool {
	for _, option := range q.Options {
		if option.Label == label {
			return true
		}
	}
	return false
}

// DecodeQuestionAnswers returns the answers in a question resolution.
func DecodeQuestionAnswers(resolution PermissionResolution) ([]QuestionAnswer, error) {
	raw, ok := resolution.Metadata[QuestionAnswersKey]
	if !ok {
		return nil, fmt.Errorf("resolution has no answers")
	}
	var answers []QuestionAnswer
	if err := json.Unmarshal([]byte(raw), &answers); err != nil {
		return nil, fmt.Errorf("decode answers: %w", err)
	}
	return answers, nil
}
