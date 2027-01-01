package app

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/lib/llm"
)

func TestIdleCompactionProviderPolicy(t *testing.T) {
	tests := []struct {
		name, endpoint, model, key, param string
		delay, ttl                        time.Duration
	}{
		{name: "local", endpoint: "http://127.0.0.1:8080/v1", model: "qwen", delay: 30 * time.Minute},
		{name: "gateway", endpoint: "https://gateway.test/v1", model: "gpt-5.6", delay: 30 * time.Minute},
		{name: "gateway known TTL", endpoint: "https://gateway.test/v1", model: "gpt-5.6", key: "prompt_cache_options", param: `{"ttl":"30m"}`, delay: 27 * time.Minute, ttl: 30 * time.Minute},
		{name: "earlier OpenAI", endpoint: "https://api.openai.com/v1", model: "gpt-5.4", delay: 30 * time.Minute},
		{name: "OpenAI default", endpoint: "https://api.openai.com/v1", model: "gpt-5.6-sol", delay: 27 * time.Minute, ttl: 30 * time.Minute},
		{name: "OpenAI extended", endpoint: "https://api.openai.com/v1", model: "gpt-5.6", key: "prompt_cache_options", param: `{"ttl":"12h"}`, delay: 10*time.Hour + 48*time.Minute, ttl: 12 * time.Hour},
		{name: "Anthropic default", endpoint: "https://gateway.test/v1", model: "anthropic/claude-sonnet"},
		{name: "Anthropic extended", endpoint: "https://gateway.test/v1", model: "claude-sonnet", key: "cache_control", param: `{"type":"ephemeral","ttl":"1h"}`, delay: 54 * time.Minute, ttl: time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings := runtimeSettings{BaseURL: tt.endpoint, Model: tt.model}
			if tt.key != "" {
				settings.Params = map[string]json.RawMessage{tt.key: json.RawMessage(tt.param)}
			}
			policy := idleCompactionPolicy(config.Config{}, settings, config.IdleCompactionSettings{}, nil)
			if policy.After != tt.delay || policy.TTL != tt.ttl || (tt.delay != 0 && policy.MinTokens != 100000) {
				t.Fatalf("unexpected policy: %+v", policy)
			}
		})
	}
}

type tuiIdleTestOutput chan string

func (w tuiIdleTestOutput) Write(p []byte) (int, error) {
	if text := string(p); strings.Contains(text, "Compacting context") || strings.Contains(text, "Compacted while idle") {
		w <- text
	}
	return len(p), nil
}

func TestTUIIdleCompactionShowsQueuedPrompt(t *testing.T) {
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	model := fakellm.New(t,
		fakellm.Text(strings.Repeat("Earlier exploration. ", 200)),
		fakellm.Text("Recent answer."),
		fakellm.Turn{Summary: true, Text: "Summary for the next turn", Wait: release},
		fakellm.Text("Response to the queued turn."),
	)
	input, send := io.Pipe()
	defer send.Close()
	_, _, restore := setupTUIStreams(t, "")
	defer restore()
	notices := make(tuiIdleTestOutput, 8)
	stdin, stderr = input, notices
	root := t.TempDir()
	session, err := agent.NewAgentSession("tui", "idle", agent.SessionParams{
		BaseDir: root, WorkspaceDir: root, Provider: llm.NewOpenAIProvider("key", model.URL, fakellm.Model),
		ContextWindow: 20000, KeepRecentTokens: 10, SummaryTokens: 64,
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer input.Close()
		done <- startTUI(session, log.New(), fakellm.Model, "", "general", root, nil, newTestRegistry(),
			nil, false, output.ModeCompact, true, "", false, startupResources{}, scheduleDefaults(nil),
			tuiHooks{idleCompaction: agent.IdleCompactionPolicy{After: 150 * time.Millisecond, MinTokens: 32}}, tuiPeerOptions{})
	}()
	defer func() {
		unblock()
		_ = send.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			_ = session.Close()
			t.Error("TUI did not exit")
		}
	}()
	expectNotice := func(fragment string) {
		t.Helper()
		select {
		case text := <-notices:
			if !strings.Contains(text, fragment) {
				t.Fatalf("notice %q does not contain %q", text, fragment)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing TUI notice %q", fragment)
		}
	}
	if _, err := fmt.Fprintln(send, "Investigate the auth flow.\nWhat did you find?"); err != nil {
		t.Fatal(err)
	}
	expectNotice("Compacting context")
	if _, err := fmt.Fprintln(send, "What should I remember?"); err != nil {
		t.Fatal(err)
	}
	expectNotice("your message is queued")
	unblock()
	expectNotice("Compacted while idle")
	if _, err := fmt.Fprintln(send, "/exit"); err != nil {
		t.Fatal(err)
	}
	request := model.Request(3)
	if !strings.Contains(string(request.Raw), "Summary for the next turn") || !strings.Contains(request.LastUserMessage().Content, "What should I remember?") {
		t.Fatal("TUI did not send the queued prompt with the summary")
	}
}

func TestIdleCompactionConfigAndFlagPrecedence(t *testing.T) {
	var cfg config.Config
	if err := json.Unmarshal([]byte(`{
		"idleCompactionAfter": "45m",
		"idleCompactionMinTokens": 200000,
		"provider": {"alias": {"models": {"m": {"limit": {"idleCompactionAfter": "20m"}}}}}
	}`), &cfg); err != nil {
		t.Fatal(err)
	}
	settings := runtimeSettings{BaseURL: "https://gateway.test/v1", ActiveModelRef: "alias/m", Model: "m"}
	policy := idleCompactionPolicy(cfg, settings, config.IdleCompactionSettings{}, nil)
	if policy.After != 20*time.Minute || policy.MinTokens != 200000 {
		t.Fatalf("model config didn't overlay global config: %+v", policy)
	}
	env := mapGetenv(map[string]string{"CARETZ_IDLE_COMPACTION_AFTER": "17m", "CARETZ_IDLE_COMPACTION_MIN_TOKENS": "150000"})
	flags := baseFlagValues{IdleCompactionAfter: "5m", Changed: map[string]bool{"idle-compaction-after": true}}
	overrides, err := idleCompactionOverrides(flags, env)
	if err != nil {
		t.Fatal(err)
	}
	policy = idleCompactionPolicy(cfg, settings, overrides, nil)
	if policy.After != 5*time.Minute || policy.MinTokens != 150000 {
		t.Fatalf("wrong flag or environment precedence: %+v", policy)
	}
	flags.NoIdleCompaction = true
	overrides, err = idleCompactionOverrides(flags, env)
	if err != nil {
		t.Fatal(err)
	}
	if idleCompactionPolicy(cfg, settings, overrides, nil).After != 0 {
		t.Fatal("disable flag didn't turn off idle compaction")
	}
	flags.IdleCompactionAfter = "0s"
	if _, err := idleCompactionOverrides(flags, env); err == nil {
		t.Fatal("accepted a non-positive delay")
	}
}
