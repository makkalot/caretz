package llm

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// streamServer streams "hel" then "lo". stall(n) tells request n to go
// silent after its first chunk until the client gives up; delay is the
// wait before the first byte.
func streamServer(t *testing.T, delay time.Duration, stall func(n int64) bool) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		flusher := w.(http.Flusher)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		time.Sleep(delay)
		chunk := func(text string) {
			_, _ = fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", text)
			flusher.Flush()
		}
		chunk("hel")
		if stall(n) {
			<-r.Context().Done()
			return
		}
		chunk("lo")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

// A stream that starts and then goes silent is retried after the idle
// timeout, not after the whole request timeout.
func TestStalledStreamIsRetriedAfterTheIdleTimeout(t *testing.T) {
	server, requests := streamServer(t, 0, func(n int64) bool { return n == 1 })
	provider := NewOpenAIProviderWithOptions("key", server.URL, "model", OpenAIProviderOptions{
		RequestTimeout: time.Minute, StreamIdleTimeout: 200 * time.Millisecond,
		MaxAttempts: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond,
	})
	var retried []RetryInfo
	ctx := WithRetryHandler(context.Background(), func(info RetryInfo) { retried = append(retried, info) })
	start := time.Now()
	response, err := ChatContext(ctx, provider, "", []Message{{Role: RoleUser, Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "hello" || requests.Load() != 2 {
		t.Fatalf("content %q after %d requests", response.Content, requests.Load())
	}
	if len(retried) != 1 || !strings.Contains(retried[0].Error.Error(), "stopped sending for 200ms") {
		t.Fatalf("retries = %+v", retried)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("took %s", elapsed)
	}
}

// The wait for the first byte is the request timeout's job: a long prompt
// that takes a while to start answering is not cut off.
func TestSlowFirstTokenIsNotIdle(t *testing.T) {
	server, requests := streamServer(t, 500*time.Millisecond, func(int64) bool { return false })
	provider := NewOpenAIProviderWithOptions("key", server.URL, "model", OpenAIProviderOptions{
		RequestTimeout: time.Minute, StreamIdleTimeout: 100 * time.Millisecond, MaxAttempts: 1,
	})
	response, err := provider.Chat("", []Message{{Role: RoleUser, Content: "hi"}}, nil, nil)
	if err != nil || response.Content != "hello" || requests.Load() != 1 {
		t.Fatalf("content %q, %d requests, %v", response.Content, requests.Load(), err)
	}
}
