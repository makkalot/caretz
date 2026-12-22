package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/lib/llm"
)

func TestLoadReasoningReplay(t *testing.T) {
	for _, tt := range []struct {
		name, model, fields, wantError string
	}{
		{"valid", "qwen", `"reasoningReplay":"all","reasoningReplayBudget":42`, ""},
		{"invalid mode", "qwen", `"reasoningReplay":"forever"`, "reasoningReplay must be one of"},
		{"empty mode", "qwen", `"reasoningReplay":""`, "reasoningReplay must be one of"},
		{"zero budget", "qwen", `"reasoningReplayBudget":0`, "reasoningReplayBudget must be positive"},
		{"negative budget", "qwen", `"reasoningReplayBudget":-7`, "reasoningReplayBudget must be positive"},
		{"fractional budget", "qwen", `"reasoningReplayBudget":1.5`, "reasoningReplayBudget"},
		{"DeepSeek default", "DeepSeek-v4", `"reasoningReplayBudget":8`, "reasoningReplayBudget cannot be used with DeepSeek"},
		{"DeepSeek all", "DeepSeek-v4", `"reasoningReplay":"all","reasoningReplayBudget":8`, "reasoningReplayBudget cannot be used with DeepSeek"},
		{"DeepSeek current turn", "DeepSeek-v4", `"reasoningReplay":"current-turn","reasoningReplayBudget":8`, ""},
		{"DeepSeek default without budget", "DeepSeek-v4", `"protocol":"chat-completions"`, ""},
		{"non-DeepSeek default", "qwen", `"protocol":"chat-completions"`, ""},
		{"Responses settings", "qwen", `"protocol":"responses","reasoningReplay":"all","reasoningReplayBudget":42,"params":{"store":true}`, ""},
		{"Chat Completions store", "qwen", `"protocol":"chat-completions","params":{"store":true}`, "params.store is not allowed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			data := fmt.Sprintf(`{"activeModel":"local/preset","provider":{"local":{"local":true,"options":{"baseURL":"https://gpu.test/v1"},"models":{"preset":{"model":%q,%s}}}}}`, tt.model, tt.fields)
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path, "")
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("config error = %v, want %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := cfg.Resolve()
			if err != nil {
				t.Fatal(err)
			}
			if tt.name == "valid" || tt.name == "Responses settings" {
				want := llm.ReasoningReplayOptions{Mode: llm.ReplayAll, Budget: 42, Local: true}
				if resolved.ReasoningReplay != want {
					t.Fatalf("replay settings = %+v, want %+v", resolved.ReasoningReplay, want)
				}
			}
			if tt.name == "DeepSeek default without budget" && resolved.ReasoningReplay.Mode != llm.ReplayAll {
				t.Fatalf("DeepSeek default = %q, want all", resolved.ReasoningReplay.Mode)
			}
			if tt.name == "non-DeepSeek default" && resolved.ReasoningReplay.Mode != llm.ReplayCurrentTurn {
				t.Fatalf("default = %q, want current-turn", resolved.ReasoningReplay.Mode)
			}
			if tt.name == "Responses settings" && string(resolved.Params["store"]) != "true" {
				t.Fatalf("store = %s, want true", resolved.Params["store"])
			}
		})
	}
}
