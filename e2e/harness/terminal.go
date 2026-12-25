package harness

import (
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// screenTimeout bounds one WaitFor. Text normally shows within a second.
const screenTimeout = 30 * time.Second

// Terminal is caretz running in a pseudo-terminal, as a person sees it: it
// asks its questions and draws its prompt, which it doesn't with piped input.
type Terminal struct {
	e          *Env
	args       []string
	cmd        *exec.Cmd
	controller *os.File
	output     lockedBuffer
	exited     chan error
	seen       int // how much of the screen text WaitFor has matched
}

// StartTerminal starts caretz like Run, in a pseudo-terminal. Close ends it.
func (e *Env) StartTerminal(args ...string) *Terminal {
	e.t.Helper()
	controller, terminal, err := openPTY()
	if err != nil {
		e.t.Fatalf("open a pseudo-terminal: %v", err)
	}
	if err := unix.IoctlSetWinsize(int(terminal.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 50, Col: 200}); err != nil {
		e.t.Fatalf("size the pseudo-terminal: %v", err)
	}
	full := append(append([]string{}, e.BaseArgs...), e.locationArgs()...)
	full = append(full, args...)
	term := &Terminal{e: e, args: full, controller: controller, exited: make(chan error, 1)}
	term.cmd = exec.Command(binaryPath, full...)
	term.cmd.Dir = e.WorkDir()
	term.cmd.Env = append(e.environ(), "TERM=xterm-256color")
	term.cmd.Stdin, term.cmd.Stdout, term.cmd.Stderr = terminal, terminal, terminal
	term.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := term.cmd.Start(); err != nil {
		e.t.Fatalf("start caretz: %v", err)
	}
	_ = terminal.Close()
	go func() {
		// Reading fails once caretz has exited and closed its end.
		buf := make([]byte, 32*1024)
		for {
			n, err := controller.Read(buf)
			_, _ = term.output.Write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	go func() { term.exited <- term.cmd.Wait() }()
	// A scenario that failed before Close leaves caretz running; Kill on an
	// exited process is a harmless error.
	e.t.Cleanup(func() {
		_ = term.cmd.Process.Kill()
		_ = controller.Close()
	})
	return term
}

// Press sends keys as typed; "\r" is Enter.
func (term *Terminal) Press(keys string) {
	term.e.t.Helper()
	if _, err := term.controller.WriteString(keys); err != nil {
		term.e.t.Fatalf("type into caretz: %v\n%s", err, term.result().Dump())
	}
}

// WaitFor waits until text appears after what the previous WaitFor matched.
func (term *Terminal) WaitFor(text string) {
	term.e.t.Helper()
	term.PressUntil("", text)
}

// PressUntil is WaitFor that also presses keys again and again, for a screen
// that shows work done in the background only after the next key.
func (term *Terminal) PressUntil(keys, text string) {
	term.e.t.Helper()
	deadline := time.Now().Add(screenTimeout)
	var pressed time.Time
	for time.Now().Before(deadline) {
		screen := term.text()
		if i := strings.Index(screen[min(term.seen, len(screen)):], text); i >= 0 {
			term.seen += i + len(text)
			return
		}
		if keys != "" && time.Since(pressed) > 200*time.Millisecond {
			term.Press(keys)
			pressed = time.Now()
		}
		select {
		case err := <-term.exited:
			term.exited <- err
			term.e.t.Fatalf("caretz exited (%v) before it showed %q\n%s", err, text, term.result().Dump())
		case <-time.After(10 * time.Millisecond):
		}
	}
	term.e.t.Fatalf("caretz didn't show %q within %s\n%s", text, screenTimeout, term.result().Dump())
}

// Close presses Ctrl-C, which leaves an idle prompt, and waits for caretz to
// exit. The result's Stdout is everything the terminal showed.
func (term *Terminal) Close() *Result {
	term.e.t.Helper()
	// A Ctrl-C that arrives while a turn is still ending only cancels that
	// turn, so press it again if caretz stays.
	deadline := time.Now().Add(DefaultTimeout)
	for time.Now().Before(deadline) {
		_, _ = term.controller.WriteString("\x03")
		select {
		case err := <-term.exited:
			res := term.result()
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				res.ExitCode = exitErr.ExitCode()
			}
			return res
		case <-time.After(2 * time.Second):
		}
	}
	term.e.t.Fatalf("caretz didn't exit after Ctrl-C\n%s", term.result().Dump())
	return nil
}

func (term *Terminal) result() *Result {
	return &Result{t: term.e.t, Args: term.args, Stdout: term.text()}
}

var terminalControls = regexp.MustCompile(`\x1b\[[0-9;?<>=]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\x1b[()][A-Z0-9]|\x1b[=>78]|\r`)

// text is what caretz wrote to the terminal, without colors and cursor moves.
func (term *Terminal) text() string {
	return terminalControls.ReplaceAllString(term.output.String(), "")
}
