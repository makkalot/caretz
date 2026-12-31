package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/lib/llm"
)

// useModelTestEndpoint starts a loopback server, which caretz treats as a
// local model endpoint, and returns its URL.
func useModelTestEndpoint(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL
}

func TestStartupUsesContextCacheWithoutProbing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var requests atomic.Int32
	serverURL := useModelTestEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			requests.Add(1)
			_, _ = fmt.Fprint(w, `{"data":[{"id":"qwen","meta":{"n_ctx_train":131072}}]}`)
		case "/props":
			requests.Add(1)
			_, _ = fmt.Fprint(w, `{"default_generation_settings":{"n_ctx":4096}}`)
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":{"type":"exceed_context_size_error","message":"n_prompt_tokens=18000 n_ctx=16384"}}`)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	})
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	cachePath := config.ModelCachePath(homeConfigPath)
	ctx := context.Background()
	resolve := func(explicit int) runtimeSettings {
		t.Helper()
		settings, err := resolveRuntimeSettings(config.Config{}, runtimeFlagValues{
			BaseURL: serverURL + "/v1", Model: "qwen", ContextWindow: explicit,
		}, func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		settings.loadContextWindow(config.Config{}, settings.ActiveModelRef, modelContextDiscovery{cachePath: cachePath})
		return settings
	}
	if got := resolve(48000); got.ContextWindow != 48000 || got.contextSource != contextSourceConfig || requests.Load() != 0 {
		t.Fatalf("explicit context = %d (%s), probe requests = %d", got.ContextWindow, got.contextSource, requests.Load())
	}
	var stderr strings.Builder
	args := []string{"--workspace", t.TempDir(), "--base-url", serverURL + "/v1", "--model", "qwen"}
	start := func(args []string) runtimeSettings {
		t.Helper()
		rt, code := BuildRuntime(ctx, args, &stderr)
		if code != 0 {
			t.Fatalf("startup failed: %s", stderr.String())
		}
		if requests.Load() != 0 {
			t.Fatalf("startup sent %d metadata requests", requests.Load())
		}
		return rt.Settings
	}
	if got := start(args); got.ContextWindow != fallbackContextWindow || got.contextSource != contextSourceFallback {
		t.Fatalf("empty cache: %s", modelSummary(got, ""))
	}
	for _, age := range []time.Duration{time.Hour, 0} {
		if err := config.UpdateModelCache(cachePath, func(cache *config.ModelCache) {
			cache.SetModelContext(serverURL+"/v1", "qwen", 32768, time.Now().Add(-age))
		}); err != nil {
			t.Fatal(err)
		}
		if got := start(args); !strings.Contains(modelSummary(got, ""), "ctx=32768 (server)") {
			t.Fatalf("cache age %s: %s", age, modelSummary(got, ""))
		}
	}
	disabled := start(append(args, "--no-model-discovery"))
	if disabled.ContextWindow != fallbackContextWindow {
		t.Fatalf("disabled discovery: %s", modelSummary(disabled, ""))
	}

	settings := start(args)
	provider := llm.NewOpenAIProviderWithOptions(settings.APIKey, settings.BaseURL, settings.Model, llm.OpenAIProviderOptions{
		MaxAttempts: 1, OnContextOverflow: settings.contextOverflowHandler(),
	})
	if _, err := llm.ChatContext(ctx, provider, "", nil, nil, nil); !llm.IsContextSizeError(err) {
		t.Fatalf("expected context overflow, got %v", err)
	}
	if got := start(args); got.ContextWindow != 16384 {
		t.Fatalf("overflow window: %s", modelSummary(got, ""))
	}
}
