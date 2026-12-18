package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

type modelMetadata struct {
	ID               string          `json:"id"`
	OwnedBy          json.RawMessage `json:"owned_by"`
	RuntimeContext   json.RawMessage `json:"n_ctx"`
	MaxModelLen      json.RawMessage `json:"max_model_len"`
	ContextLength    json.RawMessage `json:"context_length"`
	MaxContextLength json.RawMessage `json:"max_context_length"`
	Meta             json.RawMessage `json:"meta"`
}

func (m modelMetadata) trainingContext() json.RawMessage {
	var meta struct {
		TrainingContext json.RawMessage `json:"n_ctx_train"`
	}
	_ = json.Unmarshal(m.Meta, &meta)
	return meta.TrainingContext
}

func (m modelMetadata) contextWindow() int {
	for _, field := range []json.RawMessage{m.RuntimeContext, m.MaxModelLen, m.ContextLength, m.MaxContextLength, m.trainingContext()} {
		var value int
		if json.Unmarshal(field, &value) == nil && value > 0 {
			return value
		}
	}
	return 0
}

func (m modelMetadata) llamaCPP() bool {
	var owner string
	_ = json.Unmarshal(m.OwnedBy, &owner)
	return owner == "llamacpp" || owner == "llama.cpp" || len(m.trainingContext()) > 0
}

// DiscoverOpenAIModels returns the advertised IDs and any context windows
// reported by a local OpenAI-compatible server. The caller sets the total
// request deadline on ctx. llama.cpp's single-model /props can override the
// model metadata with the actual runtime limit. opts.HTTPClient, when set,
// sends the probes; it is copied so redirects are refused without changing
// the caller's client.
func DiscoverOpenAIModels(ctx context.Context, apiKey, baseURL string, opts OpenAIProviderOptions) ([]string, map[string]int, error) {
	var client http.Client
	if opts.HTTPClient != nil {
		client = *opts.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	opts.HTTPClient = &client
	opts.DisableRequestTimeout = true
	p := NewOpenAIProviderWithOptions(apiKey, strings.TrimSpace(baseURL), "", opts).(*openAIProvider)
	metadata := make(map[string]modelMetadata)
	models, err := p.listModels(ctx, metadata)
	windows := make(map[string]int, len(models))
	for id, model := range metadata {
		windows[id] = model.contextWindow()
	}
	if err != nil || len(models) != 1 || !metadata[models[0]].llamaCPP() {
		return models, windows, err
	}
	propsURL, err := url.Parse(p.baseURL)
	if err != nil {
		return models, windows, nil
	}
	propsURL.Path = strings.TrimSuffix(propsURL.Path, "/v1") + "/props"
	propsURL.RawPath = ""
	var props struct {
		DefaultGenerationSettings struct {
			ContextWindow int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	if p.getModelMetadata(ctx, propsURL.String(), &props) == nil && props.DefaultGenerationSettings.ContextWindow > 0 {
		windows[models[0]] = props.DefaultGenerationSettings.ContextWindow
	}
	return models, windows, nil
}
