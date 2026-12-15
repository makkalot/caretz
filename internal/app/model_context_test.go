package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/lib/llm"
)

type modelTestTransport struct{ http.Handler }

func (t modelTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	t.ServeHTTP(recorder, req)
	return recorder.Result(), nil
}

func useModelTestEndpoint(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	client := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: modelTestTransport{handler}}
	t.Cleanup(func() { http.DefaultClient = client })
	return "http://localhost:8080"
}

func TestModelContextDiscoveryAndOverflowCache(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	var requests atomic.Int32
	var runtimeWindow atomic.Int32
	runtimeWindow.Store(32768)
	serverURL := useModelTestEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			requests.Add(1)
			_, _ = fmt.Fprint(w, `{"data":[{"id":"qwen","meta":{"n_ctx_train":131072}}]}`)
		case "/props":
			requests.Add(1)
			_, _ = fmt.Fprintf(w, `{"default_generation_settings":{"n_ctx":%d}}`, runtimeWindow.Load())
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
		settings.discoverContext(ctx, config.Config{}, modelContextDiscovery{cachePath: cachePath})
		return settings
	}
	if got := resolve(48000); got.ContextWindow != 48000 || got.contextSource != "config" || requests.Load() != 0 {
		t.Fatalf("explicit context = %d (%s), probe requests = %d", got.ContextWindow, got.contextSource, requests.Load())
	}
	var stderr strings.Builder
	args := []string{"--workspace", t.TempDir(), "--base-url", serverURL + "/v1", "--model", "qwen"}
	disabled, code := BuildRuntime(ctx, append(args, "--no-model-discovery"), &stderr)
	if code != 0 {
		t.Fatalf("startup with discovery disabled failed: %s", stderr.String())
	}
	if disabled.Settings.ContextWindow != fallbackContextWindow || requests.Load() != 0 {
		t.Fatalf("disabled discovery: window=%d requests=%d", disabled.Settings.ContextWindow, requests.Load())
	}
	rt, code := BuildRuntime(ctx, args, &stderr)
	if code != 0 {
		t.Fatalf("startup failed: %s", stderr.String())
	}
	settings := rt.Settings
	if settings.ContextWindow != 32768 || settings.contextSource != "server" || !strings.Contains(modelSummary(settings, ""), "ctx=32768 (server)") {
		t.Fatalf("initial model: %s", modelSummary(settings, ""))
	}
	if got := resolve(0); got.ContextWindow != 32768 || requests.Load() != 2 {
		t.Fatalf("cached window = %d, probe requests = %d", got.ContextWindow, requests.Load())
	}

	provider := llm.NewOpenAIProviderWithOptions(settings.APIKey, settings.BaseURL, settings.Model, llm.OpenAIProviderOptions{
		MaxAttempts: 1, OnContextOverflow: settings.contextOverflowHandler(),
	})
	if _, err := llm.ChatContext(ctx, provider, "", nil, nil, nil); !llm.IsContextSizeError(err) {
		t.Fatalf("expected context overflow, got %v", err)
	}
	if got := resolve(0); got.ContextWindow != 16384 || requests.Load() != 2 {
		t.Fatalf("overflow window = %d, probe requests = %d", got.ContextWindow, requests.Load())
	}
	if err := config.UpdateModelCache(cachePath, func(cache *config.ModelCache) {
		cache.Context[settings.BaseURL][settings.Model] = config.CachedModelContext{
			Window: 16384, FetchedAt: time.Now().Add(-config.ModelContextTTL),
		}
	}); err != nil {
		t.Fatal(err)
	}
	runtimeWindow.Store(4096)
	if got := resolve(0); got.ContextWindow != 4096 || got.ReservedTokens >= got.ContextWindow || requests.Load() != 4 {
		t.Fatalf("refreshed window = %d, reserve = %d, probe requests = %d", got.ContextWindow, got.ReservedTokens, requests.Load())
	}
}

func TestModelContextProbeTimeoutFallsBack(t *testing.T) {
	serverURL := useModelTestEndpoint(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		http.Error(w, "probe cancelled", http.StatusServiceUnavailable)
	})
	settings, err := resolveRuntimeSettings(config.Config{}, runtimeFlagValues{
		BaseURL: serverURL + "/v1", Model: "qwen",
	}, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	settings.discoverContext(ctx, config.Config{}, modelContextDiscovery{cachePath: filepath.Join(t.TempDir(), "models.json")})
	if settings.ContextWindow != 200000 || settings.contextSource != "fallback" || ctx.Err() != nil {
		t.Fatalf("slow metadata endpoint: %s, parent context error: %v", modelSummary(settings, ""), ctx.Err())
	}
}
