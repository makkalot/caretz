package app

import (
	"testing"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/lib/llm"
)

func TestRuntimeReasoningReplayFollowsSelectedModel(t *testing.T) {
	local, hosted := true, false
	all, off, budget := llm.ReplayAll, llm.ReplayOff, 42
	cfg := config.Config{
		ActiveModel: "gpu/qwen",
		Provider: map[string]config.Provider{
			"gpu": {
				Local: &local, Options: config.ProviderOptions{BaseURL: stringPtr("https://gpu.test/v1")},
				Models: map[string]config.Model{"qwen": {ReasoningReplay: &all, ReasoningReplayBudget: &budget}},
			},
			"hosted": {
				Local: &hosted, Options: config.ProviderOptions{BaseURL: stringPtr("http://127.0.0.1:8080/v1")},
				Models: map[string]config.Model{"qwen": {ReasoningReplay: &off}},
			},
		},
	}
	gpu := llm.ReasoningReplayOptions{Mode: llm.ReplayAll, Budget: 42, Local: true}
	for _, tt := range []struct {
		name  string
		flags runtimeFlagValues
		env   map[string]string
		want  llm.ReasoningReplayOptions
	}{
		{"configured local on public hostname", runtimeFlagValues{}, nil, gpu},
		{"configured hosted on loopback", runtimeFlagValues{Model: "hosted/qwen"}, nil, llm.ReasoningReplayOptions{Mode: off}},
		{"raw model", runtimeFlagValues{Model: "raw-qwen"}, nil, llm.ReasoningReplayOptions{}},
		{"ad hoc endpoint", runtimeFlagValues{}, map[string]string{"OPENAI_API_BASE_URL": "https://other.test/v1"}, llm.ReasoningReplayOptions{Mode: all, Budget: 42}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveRuntimeSettings(cfg, tt.flags, mapGetenv(tt.env))
			if err != nil || got.ReasoningReplay != tt.want {
				t.Fatalf("replay settings = %+v, error %v, want %+v", got.ReasoningReplay, err, tt.want)
			}
		})
	}
	restored, err := settingsForSessionRuntime(cfg, runtimeSettings{}, sessionRuntimeState{ModelRef: "gpu/qwen"})
	if err != nil || restored.ReasoningReplay != gpu {
		t.Fatalf("resume replay settings = %+v, error %v, want %+v", restored.ReasoningReplay, err, gpu)
	}
}
