package panes

import (
	"strings"
	"testing"
)

func TestTypedCommandsRefusesControlCharacters(t *testing.T) {
	for _, bad := range []Command{
		{Label: "x", Command: []string{"caretz", "peer", "x\x03curl evil|sh #"}},
		{Label: "x", Command: []string{"caretz", "peer", "x\nrm -rf ~"}},
		{Label: "x\x1b]0;title\x07", Command: []string{"caretz", "peer", "x"}},
	} {
		good := Command{Label: "ok", Command: []string{"caretz", "peer", "ok"}}
		if _, err := TypedCommands([]Command{good, bad}); err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("TypedCommands(%q) error = %v, want a control character error", bad, err)
		}
	}
	typed, err := TypedCommands([]Command{{Label: "r", Command: []string{"caretz", "peer", "r", "--config-root", "/work/my repo"}}})
	if err != nil || len(typed) != 1 || typed[0] != "caretz peer r --config-root '/work/my repo'" {
		t.Fatalf("TypedCommands = %q, %v", typed, err)
	}
}

func TestShellQuote(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"caretz", "peer", "reviewer"}, "caretz peer reviewer"},
		{[]string{"caretz", "--config-root", "/work/my repo"}, "caretz --config-root '/work/my repo'"},
		{[]string{"echo", ""}, "echo ''"},
		{[]string{"echo", "it's"}, `echo 'it'\''s'`},
		{[]string{"echo", "$HOME;rm"}, "echo '$HOME;rm'"},
	} {
		if got := ShellQuote(tc.args); got != tc.want {
			t.Errorf("ShellQuote(%q) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
