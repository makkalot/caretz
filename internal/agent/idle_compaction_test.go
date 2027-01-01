package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/lib/llm"
)

type idleTestTransport func(*http.Request) (*http.Response, error)

func (f idleTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type idleTestTimer struct {
	run   func()
	delay time.Duration
	done  atomic.Bool
}

func (t *idleTestTimer) Stop() bool { return !t.done.Swap(true) }

func (t *idleTestTimer) fire() {
	if !t.done.Swap(true) {
		go t.run()
	}
}

func receiveIdleTest[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case value := <-events:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for idle compaction test event")
		var zero T
		return zero
	}
}

func TestIdleCompactionTimerAndQueuedTurn(t *testing.T) {
	for _, mode := range []string{"success", "tool call rejected", "expired", "close"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			requests := make(chan string, 8)
			timers := make(chan *idleTestTimer, 8)
			notices := make(chan string, 8)
			release := make(chan struct{})
			var offset atomic.Int64
			provider := llm.NewOpenAIProviderWithOptions("key", "https://provider.test/v1", "test-model", llm.OpenAIProviderOptions{
				Protocol: llm.ProtocolResponses,
				HTTPClient: &http.Client{Transport: idleTestTransport(func(r *http.Request) (*http.Response, error) {
					body, err := io.ReadAll(r.Body)
					if err != nil {
						return nil, err
					}
					requests <- string(body)
					out := []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": "ordinary reply"}}}}
					if strings.Contains(string(body), "Summarize only the conversation") {
						select {
						case <-release:
						case <-r.Context().Done():
							return nil, r.Context().Err()
						}
						if mode == "tool call rejected" {
							out = []any{map[string]any{"type": "function_call", "name": "unwanted", "call_id": "unexpected", "arguments": "{}"}}
						} else {
							out = []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": "idle summary text"}}}}
						}
					}
					reply, _ := json.Marshal(map[string]any{"output": out})
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(reply)))}, nil
				})},
			})
			a, err := NewAgentSession("test", "idle", SessionParams{
				BaseDir: t.TempDir(), Provider: provider, SystemPrompt: "Keep the prefix",
				ContextWindow: 20000, KeepRecentTokens: 10, SummaryTokens: 64,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = a.Close() })
			a.idle.now = func() time.Time { return time.Now().Add(time.Duration(offset.Load())) }
			a.idle.afterFunc = func(delay time.Duration, run func()) interface{ Stop() bool } {
				timer := &idleTestTimer{delay: delay, run: run}
				timers <- timer
				return timer
			}
			a.EnableIdleCompaction(IdleCompactionPolicy{After: 27 * time.Minute, TTL: 30 * time.Minute, MinTokens: 100}, func(message string) { notices <- message })
			if _, err := a.Call(ctx, strings.Repeat("original details ", 250)); err != nil {
				t.Fatal(err)
			}
			receiveIdleTest(t, requests)
			first := receiveIdleTest(t, timers)
			if _, err := a.Call(ctx, "Keep this recent turn."); err != nil {
				t.Fatal(err)
			}
			receiveIdleTest(t, requests)
			timer := receiveIdleTest(t, timers)
			if !first.done.Load() || timer.delay > 27*time.Minute || timer.delay < 26*time.Minute {
				t.Fatalf("timer wasn't cancelled and rearmed for the provider deadline: %v", timer.delay)
			}
			if mode == "expired" {
				offset.Store(int64(31 * time.Minute))
				timer.fire()
				a.idle.workers.Wait()
				if len(requests) != 0 || len(notices) != 0 {
					t.Fatal("expired cache triggered compaction")
				}
				return
			}
			timer.fire()
			if got := receiveIdleTest(t, notices); got != "Compacting context…" {
				t.Fatal(got)
			}
			if got := receiveIdleTest(t, requests); !strings.Contains(got, "Summarize only the conversation") {
				t.Fatal("expected a summary request")
			}
			if mode == "close" {
				if err := a.Close(); err != nil {
					t.Fatal(err)
				}
				if a.IdleCompacting() {
					t.Fatal("Close returned before the compaction worker exited")
				}
				return
			}
			finished := make(chan error, 1)
			go func() {
				_, err := a.Call(ctx, "queued user prompt")
				finished <- err
			}()
			if got := receiveIdleTest(t, notices); !strings.Contains(got, "queued") {
				t.Fatal(got)
			}
			if len(requests) != 0 {
				t.Fatal("prompt was sent during compaction")
			}
			close(release)
			if err := receiveIdleTest(t, finished); err != nil {
				t.Fatal(err)
			}
			got := receiveIdleTest(t, requests)
			if !strings.Contains(got, "queued user prompt") || !strings.Contains(got, "Keep this recent turn") {
				t.Fatal("queued request did not retain the recent turn and prompt")
			}
			if want := mode == "success"; strings.Contains(got, "idle summary text") != want || strings.Contains(got, "original details") == want {
				t.Fatal("queued request used the wrong context")
			}
		})
	}
}

func TestIdleCacheDeadline(t *testing.T) {
	started := time.Now()
	for _, tt := range []struct {
		name        string
		offset, ttl time.Duration
		warm        bool
	}{
		{"before expiry", 54 * time.Minute, time.Hour, true},
		{"at expiry", time.Hour, time.Hour, false},
		{"after sleeping", 70 * time.Minute, time.Hour, false},
		{"clock before request", -time.Minute, time.Hour, false},
		{"unknown expiry", 40 * time.Minute, 0, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := idleCacheWarm(started, started.Add(tt.offset), tt.ttl); got != tt.warm {
				t.Fatalf("warm = %v, want %v", got, tt.warm)
			}
		})
	}
}

func TestChildSessionCannotEnableIdleCompaction(t *testing.T) {
	a, err := NewAgentSession("test", "child", SessionParams{
		BaseDir: t.TempDir(), ChildSession: true,
		Provider: llm.NewOpenAIProvider("key", "https://provider.test/v1", "model"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.EnableIdleCompaction(IdleCompactionPolicy{After: time.Minute, MinTokens: 1}, func(string) {})
	if a.idle.ctx != nil || a.IdleCompactionPolicy().After != 0 {
		t.Fatal("child session accepted an idle timer")
	}
}
