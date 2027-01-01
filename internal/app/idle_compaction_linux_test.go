package app

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"golang.org/x/sys/unix"
)

func openIdleTestTerminal(t *testing.T) (input, send *os.File) {
	t.Helper()
	send, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("pseudoterminal unavailable: %v", err)
	}
	t.Cleanup(func() { _ = send.Close() })
	if err := unix.IoctlSetPointerInt(int(send.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("unlock pseudoterminal: %v", err)
	}
	number, err := unix.IoctlGetInt(int(send.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("identify pseudoterminal: %v", err)
	}
	input, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", number), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open pseudoterminal: %v", err)
	}
	return input, send
}

func TestRawTUIQueuesMultiplePromptsDuringIdleCompaction(t *testing.T) {
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	model := fakellm.New(t,
		fakellm.Text(strings.Repeat("Earlier exploration. ", 200)),
		fakellm.Text("Recent answer."),
		fakellm.Turn{Summary: true, Text: "Summary for the next turn", Wait: release},
		fakellm.Text("First response."), fakellm.Text("Second response."),
		fakellm.Text("Background response."),
	)
	input, send := openIdleTestTerminal(t)
	defer input.Close()
	defer send.Close()
	_, _, restore := setupTUIStreams(t, "")
	defer restore()
	notices := make(tuiIdleTestOutput, 8)
	stdin, stderr = input, notices
	root := t.TempDir()
	session, err := agent.NewAgentSession("tui", "idle-raw", agent.SessionParams{
		BaseDir: root, WorkspaceDir: root, Provider: llm.NewOpenAIProvider("key", model.URL, fakellm.Model),
		ContextWindow: 20000, KeepRecentTokens: 10, SummaryTokens: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.Call(t.Context(), "Earlier question."); err != nil {
		t.Fatal(err)
	}
	turns, err := session.SubscribeAuditEvents(eventing.AgentTurnCompleted)
	if err != nil {
		t.Fatal(err)
	}
	defer turns.Close()
	state := &tuiState{session: session, cliOutput: output.NewCLIOutput(output.ModeCompact),
		registry: newTestRegistry(), outputMode: output.ModeCompact, asyncWake: make(chan struct{}, 1)}
	session.EnableIdleCompaction(agent.IdleCompactionPolicy{After: 150 * time.Millisecond, MinTokens: 200}, state.idleNotice)
	done := make(chan error, 1)
	go func() {
		err := runRawTUI(state, root, nil)
		state.close()
		done <- err
	}()
	defer func() {
		unblock()
		poll := time.NewTicker(25 * time.Millisecond)
		defer poll.Stop()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
				return
			case <-poll.C:
				_, _ = send.Write([]byte{0x04}) // Ctrl-D exits the editor when it is ready.
			case <-deadline.C:
				_ = send.Close()
				_ = session.Close()
				t.Error("raw TUI did not exit")
				return
			}
		}
	}()
	waitForNotice := func(want string) {
		t.Helper()
		select {
		case text := <-notices:
			if !strings.Contains(text, want) {
				t.Fatalf("notice %q does not contain %q", text, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing notice %q", want)
		}
	}
	_, _ = fmt.Fprintln(send, "What did you find?")
	waitForNotice("Compacting context")
	_, _ = send.Write([]byte("\x1b[Z")) // Shift+Tab must not freeze the editor during the summary.
	for _, prompt := range []string{"First queued prompt", "Second queued prompt"} {
		_, _ = fmt.Fprintln(send, prompt)
		waitForNotice("your message is queued")
	}
	request := eventing.AsyncRunRequest{RequestID: "queued-background", Mode: eventing.AsyncRunForeground, Prompt: "Background prompt"}
	if err := session.PublishAsyncEvent(t.Context(), eventing.NewAsyncRunRequested(session.ChannelID(), request)); err != nil {
		t.Fatal(err)
	}
	// Consume a wake from the queued background turn while compaction still
	// owns the session. No additional input should be required to run it.
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if len(state.asyncTurns) == 1 && len(state.asyncWake) == 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for deadline := time.Now().Add(5 * time.Second); len(model.Requests()) < 3 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if got := len(model.Requests()); got != 3 {
		t.Fatalf("got %d requests while the summary was blocked, want 3", got)
	}
	unblock()
	waitForNotice("Compacted while idle")
	for range 4 {
		select {
		case <-turns.Events():
		case <-time.After(5 * time.Second):
			t.Fatal("queued turns did not complete")
		}
	}
	for i, want := range []string{"First queued prompt", "Second queued prompt"} {
		got := model.Request(3 + i)
		if !strings.Contains(got.LastUserMessage().Content, want) || !strings.Contains(string(got.Raw), "Summary for the next turn") {
			t.Fatalf("queued request %d did not use the shared summary or arrived out of order", i)
		}
	}
	if got := model.Request(5).LastUserMessage().Content; !strings.Contains(got, "Background prompt") {
		t.Fatalf("background turn was not drained after queued prompts: %q", got)
	}
}
