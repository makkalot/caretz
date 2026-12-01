package eventing

import (
	"strings"
	"testing"
)

func TestValidateQuestionAnswers(t *testing.T) {
	questions := []Question{
		{Header: "Storage", Question: "Which?", Options: []QuestionOption{{Label: "SQLite"}, {Label: "Files"}}},
		{Header: "Signals", Question: "Which?", MultiSelect: true, Options: []QuestionOption{{Label: "Metrics"}, {Label: "Logs"}}},
	}
	cases := []struct {
		name    string
		answers []QuestionAnswer
		wantErr string
	}{
		{"options", []QuestionAnswer{{Selected: []string{"SQLite"}}, {Selected: []string{"Metrics", "Logs"}}}, ""},
		{"own text only", []QuestionAnswer{{Other: "Redis"}, {Selected: []string{"Logs"}, Other: "traces"}}, ""},
		{"option and own text on single-select", []QuestionAnswer{{Selected: []string{"Files"}, Other: "for now"}, {Other: "none"}}, ""},
		{"too few", []QuestionAnswer{{Selected: []string{"SQLite"}}}, "got 1 answers for 2 questions"},
		{"too many", []QuestionAnswer{{Other: "a"}, {Other: "b"}, {Other: "c"}}, "got 3 answers for 2 questions"},
		{"empty", []QuestionAnswer{{Selected: []string{"SQLite"}}, {Other: "  "}}, "answer 2: choose an option"},
		{"two on single-select", []QuestionAnswer{{Selected: []string{"SQLite", "Files"}}, {Other: "x"}}, "takes one option"},
		{"unknown label", []QuestionAnswer{{Selected: []string{"Redis"}}, {Other: "x"}}, `"Redis" is not an option`},
		{"label case differs", []QuestionAnswer{{Selected: []string{"sqlite"}}, {Other: "x"}}, `"sqlite" is not an option`},
		{"chosen twice", []QuestionAnswer{{Other: "x"}, {Selected: []string{"Logs", "Logs"}}}, "chosen twice"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateQuestionAnswers(questions, tc.answers)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
