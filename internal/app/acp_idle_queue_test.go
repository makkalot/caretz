package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/lib/llm"
)

type acpIdleTestWriter func([]byte) (int, error)

func (w acpIdleTestWriter) Write(p []byte) (int, error) { return w(p) }

func TestACPIdleQueueKeepsTimerAndResponseOrder(t *testing.T) {
	active, summary := make(chan struct{}), make(chan struct{})
	releaseActive := sync.OnceFunc(func() { close(active) })
	releaseSummary := sync.OnceFunc(func() { close(summary) })
	model := fakellm.New(t,
		fakellm.Text(strings.Repeat("Earlier investigation. ", 200)),
		fakellm.Turn{Text: "Recent answer", Wait: active},
		fakellm.Turn{Text: "Idle summary", Summary: true, Wait: summary},
		fakellm.Text("First queued answer"), fakellm.Text("Second queued answer"),
	)
	cwd := t.TempDir()
	rt := newTestACPRuntime(t, cwd, llm.NewOpenAIProvider("key", model.URL, fakellm.Model))
	rt.Settings.BaseURL, rt.Settings.KeepRecentTokens, rt.Settings.SummaryTokens = model.URL, 10, 64
	delay, minTokens := "250ms", 200
	rt.IdleCompaction = config.IdleCompactionSettings{IdleCompactionAfter: &delay, IdleCompactionMinTokens: &minTokens}
	reader, input := io.Pipe()
	defer reader.Close()
	lines := make(chan string, 250)
	queueAtFirstResponse := make(chan int, 1)
	server := &acpServer{rt: rt, in: reader, sessions: map[string]*acpSession{}}
	server.out = acpIdleTestWriter(func(p []byte) (int, error) {
		var line struct {
			ID int `json:"id"`
		}
		if json.Unmarshal(p, &line) == nil && line.ID == 5 {
			session := server.getSession("s1")
			session.mu.Lock()
			queueAtFirstResponse <- len(session.idlePromptCancels)
			session.mu.Unlock()
		}
		lines <- string(p)
		return len(p), nil
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx) }()
	defer func() {
		releaseActive()
		releaseSummary()
		cancel()
		_ = input.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("ACP did not stop")
		}
		if err := server.closeSessions(); err != nil {
			t.Error(err)
		}
	}()
	await := func(fragment string) string {
		t.Helper()
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case line := <-lines:
				if strings.Contains(line, fragment) {
					return line
				}
			case <-timeout.C:
				t.Fatalf("ACP did not send %s", fragment)
			}
		}
	}
	prompt := func(id int, text string) {
		writeRPC(t, input, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/prompt","params":{"sessionId":"s1","message":%s}}`, id, quoteJSON(text)))
	}
	writeRPC(t, input, `{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"sessionId":"s1","cwd":`+quoteJSON(cwd)+`}}`)
	await(`"id":1,`)
	prompt(2, "Investigate")
	await(`"id":2,`)
	prompt(3, "Recent question")
	for deadline := time.Now().Add(5 * time.Second); len(model.Requests()) < 2; {
		if time.Now().After(deadline) {
			t.Fatal("active prompt did not reach the model")
		}
		time.Sleep(5 * time.Millisecond)
	}
	prompt(4, "Reject this concurrent prompt")
	if line := await(`"id":4,`); !strings.Contains(line, `"code":-32000`) {
		t.Fatalf("expected busy response: %s", line)
	}
	releaseActive()
	await(`"id":3,`)
	await("Compacting context")
	prompt(5, "First queued prompt")
	await("your message is queued.")
	prompt(6, "Second queued prompt")
	await("your message is queued.")
	releaseSummary()
	await(`"id":5,`)
	if got := <-queueAtFirstResponse; got != 2 {
		t.Fatalf("first response was written after releasing its queue slot: %d prompts still queued", got)
	}
	await(`"id":6,`)
}
