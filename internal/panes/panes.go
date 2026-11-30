// Package panes holds what terminal multiplexer backends (Herdr, tmux) share
// when they open a tab of panes: the pane commands, the tab layout, and how a
// command is quoted for the shell it is typed into.
package panes

import "strings"

// Command is a labelled command to start in its own pane.
type Command struct {
	Label string
	// Command is shell-quoted by the spawner before it is typed.
	Command []string
}

// Layout arranges the panes of a spawned tab.
type Layout string

const (
	// LayoutDefault keeps the multiplexer's usual arrangement: stacked rows
	// in Herdr, tiled in tmux.
	LayoutDefault Layout = ""
	// LayoutRows stacks panes top to bottom.
	LayoutRows Layout = "rows"
	// LayoutColumns places panes side by side.
	LayoutColumns Layout = "columns"
)

// ShellQuote joins args into one POSIX shell command line.
func ShellQuote(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		if arg != "" && strings.IndexFunc(arg, needsShellQuote) < 0 {
			quoted[i] = arg
			continue
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

func needsShellQuote(r rune) bool {
	safe := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@%+,", r)
	return !safe
}
