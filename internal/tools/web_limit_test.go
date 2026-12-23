package tools

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestWebSearchLimitConfig(t *testing.T) {
	for _, value := range []any{-1, 1.5, "2", true} {
		r := &Registry{ToolConfig: Config{"webSearch": {"maxPerTurn": value}}}
		if err := r.ValidateConfig(); err == nil || !strings.Contains(err.Error(), "webSearch") {
			t.Errorf("ValidateConfig with %v (%T) = %v, want webSearch config error", value, value, err)
		}
	}
}

func TestWebSearchTurnLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		max  int
	}{
		{"configured", Config{"webSearch": {"maxPerTurn": 2}}, 2},
		{"default", nil, 15},
		{"unlimited", Config{"webSearch": {"maxPerTurn": 0}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests int
			r := &Registry{
				ToolConfig: tc.cfg, BraveSearchAPIKey: "test",
				HTTPClient: roundTripFunc(func(*http.Request) (*http.Response, error) {
					requests++
					return jsonResponse(200, `{"web":{"results":[]}}`), nil
				}),
			}
			if err := r.ValidateConfig(); err != nil {
				t.Fatal(err)
			}
			ctx, err := r.WithWebSearchTurn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			call := makeToolCall("WebSearch", "search", map[string]any{"query": "Go"})
			searches := tc.max
			if searches == 0 {
				searches = 20
			}
			notices := [...]string{
				"\n[0 web searches left this turn]",
				"\n[1 web search left this turn]",
				"\n[2 web searches left this turn]",
				"\n[3 web searches left this turn]",
			}
			for i := 1; i <= searches; i++ {
				msg, err := r.HandleToolCallContext(ctx, call)
				if err != nil {
					t.Fatalf("search %d: %v", i, err)
				}
				left := tc.max - i
				if tc.max > 0 && left < len(notices) {
					if want := notices[left]; !strings.HasSuffix(msg.Content, want) {
						t.Errorf("search %d = %q, want suffix %q", i, msg.Content, want)
					}
				} else if strings.Contains(msg.Content, "left this turn]") {
					t.Errorf("search %d has an unexpected notice: %q", i, msg.Content)
				}
			}
			if tc.max > 0 {
				_, err := r.HandleToolCallContext(ctx, call)
				want := fmt.Sprintf("web search limit reached (%d this turn). Answer with what you have and say what you could not verify", tc.max)
				if err == nil || err.Error() != want {
					t.Errorf("search after limit = %v, want %q", err, want)
				}
			}
			if requests != searches {
				t.Errorf("provider got %d requests, want %d", requests, searches)
			}
			// A direct registry call has no turn budget.
			if _, err := r.HandleToolCall(call); err != nil {
				t.Errorf("search outside a turn: %v", err)
			}
		})
	}
}

func TestWebSearchTurnCountsProviderAttempts(t *testing.T) {
	var brave, tavily int
	r := &Registry{
		ToolConfig: Config{"webSearch": {"maxPerTurn": 2}}, BraveSearchAPIKey: "test", TavilyAPIKey: "test",
		HTTPClient: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Host {
			case "api.search.brave.com":
				brave++
				return jsonResponse(503, "{}"), nil
			case "api.tavily.com":
				tavily++
				if tavily == 1 {
					return jsonResponse(503, "{}"), nil
				}
				return jsonResponse(200, `{"results":[]}`), nil
			default:
				return nil, fmt.Errorf("unexpected provider URL: %s", req.URL)
			}
		}),
	}
	ctx, err := r.WithWebSearchTurn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	empty := makeToolCall("WebSearch", "empty", map[string]any{"query": "  "})
	if _, err := r.HandleToolCallContext(ctx, empty); err == nil || !strings.Contains(err.Error(), "query is required") {
		t.Fatalf("empty search = %v, want query error", err)
	}
	unconfigured := &Registry{}
	if _, err := unconfigured.handleWebSearchToolCall(ctx, makeToolCall("WebSearch", "search", map[string]any{"query": "Go"})); err == nil || !strings.Contains(err.Error(), "provider is not configured") {
		t.Fatalf("search without provider = %v, want provider error", err)
	}
	call := makeToolCall("WebSearch", "search", map[string]any{"query": "Go"})
	if _, err := r.HandleToolCallContext(ctx, call); err == nil || !strings.Contains(err.Error(), "all web search providers failed") || !strings.HasSuffix(err.Error(), "\n[1 web search left this turn]") {
		t.Fatalf("failed search = %v, want provider failure and one search left", err)
	}
	msg, err := r.HandleToolCallContext(ctx, call)
	if err != nil || !strings.Contains(msg.Content, "source=tavily") || !strings.HasSuffix(msg.Content, "\n[0 web searches left this turn]") {
		t.Fatalf("fallback search = %q, %v", msg.Content, err)
	}
	if _, err := r.HandleToolCallContext(ctx, call); err == nil || !strings.Contains(err.Error(), "limit reached") {
		t.Errorf("search after limit = %v, want limit error", err)
	}
	if brave != 2 || tavily != 2 {
		t.Errorf("provider requests = %d Brave, %d Tavily, want 2 each", brave, tavily)
	}
}

func TestWebSearchTurnConcurrentCalls(t *testing.T) {
	const limit = 7
	var requests, successful atomic.Int32
	r := &Registry{
		ToolConfig: Config{"webSearch": {"maxPerTurn": limit}}, BraveSearchAPIKey: "test",
		HTTPClient: roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests.Add(1)
			return jsonResponse(200, `{"web":{"results":[]}}`), nil
		}),
	}
	ctx, err := r.WithWebSearchTurn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	call := makeToolCall("WebSearch", "search", map[string]any{"query": "Go"})
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 50 {
		wg.Go(func() {
			<-start
			if _, err := r.HandleToolCallContext(ctx, call); err == nil {
				successful.Add(1)
			} else if !strings.Contains(err.Error(), "limit reached") {
				t.Errorf("search: %v", err)
			}
		})
	}
	close(start)
	wg.Wait()
	if requests.Load() != limit || successful.Load() != limit {
		t.Errorf("provider requests = %d, successes = %d, want %d each", requests.Load(), successful.Load(), limit)
	}
}

func TestStructuredWebSearchBudgetAndFallback(t *testing.T) {
	var calls []string
	r := &Registry{
		ToolConfig: Config{"webSearch": {"maxPerTurn": 2}}, BraveSearchAPIKey: "test", TavilyAPIKey: "test",
		HTTPClient: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls = append(calls, req.URL.Host)
			if req.URL.Host == "api.search.brave.com" {
				return jsonResponse(503, "{}"), nil
			}
			return jsonResponse(200, `{"results":[{"title":"source","url":"https://93.184.216.34"}]}`), nil
		}),
	}
	ctx, err := r.WithWebSearchBudget(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	args := WebSearchToolArguments{Query: "query", MaxResults: 1}
	got, err := r.SearchWeb(ctx, args)
	if err != nil || len(got.Results) != 1 || got.Results[0].URL != "https://93.184.216.34" {
		t.Fatalf("structured fallback = %+v, %v", got, err)
	}
	if _, err := r.SearchWeb(ctx, args); err == nil || !strings.Contains(err.Error(), "limit reached") {
		t.Fatalf("expected budget error, got %v", err)
	}
	if len(calls) != 2 || calls[0] != "api.search.brave.com" || calls[1] != "api.tavily.com" {
		t.Fatalf("provider calls = %v", calls)
	}
}

func TestStructuredWebToolsHonorDisabledToolsAndPrivateAddresses(t *testing.T) {
	r := &Registry{BraveSearchAPIKey: "test", TavilyAPIKey: "test", HTTPClient: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Errorf("unexpected network request to %s", req.URL)
		return nil, fmt.Errorf("unexpected network request")
	})}
	disabled := r.WithDisabledTools(map[string]bool{"WebSearch": true, "WebFetch": true})
	if _, err := disabled.SearchWeb(t.Context(), WebSearchToolArguments{Query: "query"}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled search error = %v", err)
	}
	if _, err := disabled.FetchWeb(t.Context(), WebFetchToolArguments{URL: "https://93.184.216.34"}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("disabled fetch error = %v", err)
	}
	if _, err := r.FetchWeb(t.Context(), WebFetchToolArguments{URL: "http://127.0.0.1"}); err == nil || !strings.Contains(err.Error(), "blocked private") {
		t.Fatalf("private address fetch error = %v", err)
	}
}
