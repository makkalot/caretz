// Package panes holds what terminal multiplexer backends (Herdr, tmux) share
// when they open a tab of panes: the pane commands, the tab layout, how a
// command is quoted for the shell it is typed into, and how the multiplexer
// binary is called.
package panes

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

// OutputRunner invokes a multiplexer binary without a shell and returns its
// stdout.
type OutputRunner func(context.Context, string, []string) ([]byte, error)

// DefaultTimeout bounds each multiplexer call when a backend sets none.
const DefaultTimeout = 5 * time.Second

// Runner calls one multiplexer binary, each call bounded by a timeout.
type Runner struct {
	bin     string
	run     OutputRunner
	timeout time.Duration
}

// NewRunner returns a Runner for bin. A nil run executes bin directly, and a
// timeout of zero or less uses DefaultTimeout.
func NewRunner(bin string, run OutputRunner, timeout time.Duration) Runner {
	if run == nil {
		run = runOutputCommand
	}
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return Runner{bin: bin, run: run, timeout: timeout}
}

// Output runs the binary with args and returns its stdout.
func (r Runner) Output(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.run(ctx, r.bin, args)
}

func runOutputCommand(ctx context.Context, path string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = nil
	return cmd.Output()
}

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

// TypedCommands quotes each command as one shell command line, ready to be
// typed into a pane's shell. It refuses any command with a control
// character, in its label or its arguments: quoting cannot stop a terminal
// from acting on one, and a ^C or newline in the typed text would end the
// line early and run the rest as a command of its own. Spawners check every
// command before opening anything, so a bad one leaves no empty tab behind.
func TypedCommands(commands []Command) ([]string, error) {
	typed := make([]string, len(commands))
	for i, command := range commands {
		for _, text := range append([]string{command.Label}, command.Command...) {
			if strings.IndexFunc(text, unicode.IsControl) >= 0 {
				return nil, fmt.Errorf("refusing to start %q: it holds a control character", text)
			}
		}
		typed[i] = ShellQuote(command.Command)
	}
	return typed, nil
}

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
