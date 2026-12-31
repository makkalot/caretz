package story

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/makkalot/caretz/e2e/harness"
)

// TerminalStep is one thing I do or wait for while caretz runs in a terminal.
type TerminalStep struct {
	verb string
	run  func(*harness.Terminal)
}

// Sees waits until the terminal shows text, after what earlier steps saw.
func Sees(text string) TerminalStep {
	return TerminalStep{fmt.Sprintf("see %q", text), func(term *harness.Terminal) { term.WaitFor(text) }}
}

// Presses types keys without Enter, such as "y" at a question.
func Presses(keys string) TerminalStep {
	return TerminalStep{fmt.Sprintf("press %q", keys), func(term *harness.Terminal) { term.Press(keys) }}
}

// promptFooter ends the input prompt, so caretz reads keys once it shows.
const promptFooter = "(shift+tab to toggle)"

// Enters waits for the input prompt, types line, and presses Enter.
func Enters(line string) TerminalStep {
	return TerminalStep{fmt.Sprintf("enter %q", line), func(term *harness.Terminal) {
		term.WaitFor(promptFooter)
		term.Press(line + "\r")
	}}
}

// Completes waits for the input prompt, types text, and completes it with Tab
// to want. Caretz lists the project's files in the background, so Tab may need
// more than one press.
func Completes(text, want string) TerminalStep {
	return TerminalStep{fmt.Sprintf("complete %q to %q with Tab", text, want), func(term *harness.Terminal) {
		term.WaitFor(promptFooter)
		term.Press(text)
		term.PressUntil("\t", want)
	}}
}

// UseTerminal starts an interactive caretz in a real terminal, goes through
// steps, and leaves with Ctrl-C. Unlike with Type, caretz can ask questions.
// End with Sees, so caretz isn't closed in the middle of an answer.
func (w *When) UseTerminal(steps ...TerminalStep) *When {
	w.s.t.Helper()
	verbs := make([]string, len(steps))
	for i, step := range steps {
		verbs[i] = step.verb
	}
	w.s.record(phaseWhen, "I start caretz in my terminal, "+strings.Join(verbs, ", then "), nil)
	term := w.s.Env.StartTerminal()
	for _, step := range steps {
		step.run(term)
	}
	w.s.Res = term.Close()
	return w
}

// Terminal checks everything the terminal showed.
func (th *Then) Terminal(m Matcher) *Then {
	th.s.t.Helper()
	th.assert("the terminal", th.s.Res.Stdout, m)
	return th
}

// CancelFromEditorAndAsk prompts caretz from an editor, cancels the turn once
// the project has the file rel, such as one a running command creates, and
// then asks next in the same session.
func (w *When) CancelFromEditorAndAsk(prompt, rel, next string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, fmt.Sprintf("I ask caretz %q from my editor, cancel once %q exists, and then ask %q", prompt, rel, next), nil)
	client := w.s.Env.StartACP()
	client.Call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
	session := client.Call("session/new", map[string]any{"cwd": w.s.Env.WorkDir(), "mcpServers": []any{}})
	send := func(text string) float64 {
		return client.Send("session/prompt", map[string]any{
			"sessionId": session["sessionId"],
			"prompt":    []any{map[string]any{"type": "text", "text": text}},
		})
	}
	expect := func(id float64, want string) {
		w.s.t.Helper()
		resp := client.Response(id)
		if result, _ := resp["result"].(map[string]any); result["stopReason"] != want {
			w.s.t.Fatalf("story: the editor's prompt ended with %v, want %s", resp, want)
		}
	}
	first := send(prompt)
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(w.s.path(rel)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			w.s.t.Fatalf("story: %s never appeared, so the turn wasn't cancelled\n%s", rel, client.Close().Dump())
		}
		time.Sleep(10 * time.Millisecond)
	}
	client.Send("session/cancel", map[string]any{"sessionId": session["sessionId"]})
	expect(first, "cancelled")
	expect(send(next), "end_turn")
	w.s.Res = client.Close()
	return w
}
