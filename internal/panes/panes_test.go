package panes

import "testing"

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
