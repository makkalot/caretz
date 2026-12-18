package llm

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type modelMetadataTransport func(*http.Request) (*http.Response, error)

func (f modelMetadataTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDiscoverOpenAIModels(t *testing.T) {
	for _, tt := range []struct {
		name, models, props string
		want                map[string]int
	}{
		{"llama.cpp", `{"object":"list","data":[{"id":"qwen.gguf","object":"model","owned_by":"llamacpp","meta":{"n_ctx_train":131072}}]}`,
			`{"default_generation_settings":{"n_ctx":32768,"params":{"temperature":0.8}}}`, map[string]int{"qwen.gguf": 32768}},
		{"llama.cpp training limit", `{"data":[{"id":"qwen.gguf","meta":{"n_ctx_train":131072}}]}`, "", map[string]int{"qwen.gguf": 131072}},
		{"vLLM", `{"object":"list","data":[{"id":"Qwen/Qwen3","object":"model","owned_by":"vllm","max_model_len":16384},{"id":"adapter","root":"Qwen/Qwen3","max_model_len":8192}]}`,
			"", map[string]int{"Qwen/Qwen3": 16384, "adapter": 8192}},
		{"Ollama", `{"object":"list","data":[{"id":"qwen3:8b","object":"model","owned_by":"library"}]}`,
			"", map[string]int{"qwen3:8b": 0}},
		{"LM Studio OpenAI-compatible", `{"object":"list","data":[{"id":"qwen3-8b","object":"model","owned_by":"organization-owner"}]}`,
			"", map[string]int{"qwen3-8b": 0}},
		{"advertised context length", `{"data":[{"id":"model","max_model_len":"invalid","context_length":32000}]}`,
			"", map[string]int{"model": 32000}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer token" {
					t.Errorf("unexpected probe: %s %s", r.Method, r.URL.Path)
				}
				switch r.URL.Path {
				case "/v1/models":
					_, _ = io.WriteString(w, tt.models)
				case "/props":
					if tt.props == "" {
						http.NotFound(w, r)
						return
					}
					_, _ = io.WriteString(w, tt.props)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}
			client := &http.Client{Transport: modelMetadataTransport(func(req *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				handler(w, req)
				return w.Result(), nil
			})}
			models, windows, err := DiscoverOpenAIModels(context.Background(), "token", "http://localhost:8080/v1/", OpenAIProviderOptions{HTTPClient: client})
			if client.CheckRedirect != nil {
				t.Error("DiscoverOpenAIModels changed the caller's HTTP client")
			}
			if err != nil || len(models) != len(tt.want) {
				t.Fatalf("models = %v, err = %v", models, err)
			}
			for id, want := range tt.want {
				if got, ok := windows[id]; !ok || got != want {
					t.Errorf("window for %s = %d, present=%t, want %d", id, got, ok, want)
				}
			}
		})
	}
}
