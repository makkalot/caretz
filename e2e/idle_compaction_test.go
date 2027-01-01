//go:build e2e

package e2e

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/e2e/harness"
	"github.com/makkalot/caretz/e2e/story"
)

func TestIdleCompactionRejectsWorkspaceSettings(t *testing.T) {
	for _, key := range []string{"idleCompaction", "IdleCompaction"} {
		t.Run(key, func(t *testing.T) {
			s := compaction.Scenario(t, "untrusted workspace "+key+" is rejected before contacting the model")
			s.Env.NoConfigRoot = true
			s.Given().File(".caretz/config.json", `{"`+key+`":true}`)
			s.When().Ask("Start work")
			s.Then().That("caretz exits with an error", func(s *story.Story) error {
				if s.Res.ExitCode == 0 {
					return fmt.Errorf("untrusted workspace setting was accepted")
				}
				return nil
			}).Stderr(story.Contains("is not allowed in workspace config")).RequestCount(0)
		})
	}
}

func TestIdleCompactionRejectsInvalidSettings(t *testing.T) {
	tests := []struct {
		name       string
		flags      []string
		env, value string
		config     string
		diagnostic string
	}{
		{name: "invalid delay flag", flags: []string{"--idle-compaction-after", "soon"}, diagnostic: "idleCompactionAfter must be a positive duration"},
		{name: "invalid minimum flag", flags: []string{"--idle-compaction-min-tokens", "0"}, diagnostic: "idleCompactionMinTokens must be positive"},
		{name: "invalid environment switch", env: "CARETZ_IDLE_COMPACTION", value: "sometimes", diagnostic: "CARETZ_IDLE_COMPACTION must be a boolean"},
		{name: "invalid environment delay", env: "CARETZ_IDLE_COMPACTION_AFTER", value: "-1s", diagnostic: "idleCompactionAfter must be a positive duration"},
		{name: "invalid environment minimum", env: "CARETZ_IDLE_COMPACTION_MIN_TOKENS", value: "many", diagnostic: "CARETZ_IDLE_COMPACTION_MIN_TOKENS must be a positive integer"},
		{name: "invalid root idle setting", config: `{"idleCompactionAfter":"0s"}`, diagnostic: "idleCompactionAfter must be a positive duration"},
		{name: "invalid model idle setting", config: `{"provider":{"test":{"options":{"baseURL":"$MODEL_ENDPOINT"},"models":{"test":{"limit":{"idleCompactionMinTokens":-1}}}}}}`, diagnostic: "idleCompactionMinTokens must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := compaction.Scenario(t, tt.name+" is rejected before contacting the model")
			if tt.env != "" {
				s.Given().Env(tt.env, tt.value)
			}
			if tt.config != "" {
				s.Given().Config(tt.config)
			}
			s.When().Ask("Start work", tt.flags...)
			s.Then().That("caretz exits with an error", func(s *story.Story) error {
				if s.Res.ExitCode == 0 {
					return fmt.Errorf("invalid setting was accepted")
				}
				return nil
			}).Stderr(story.Contains(tt.diagnostic)).RequestCount(0)
		})
	}
}

func TestIdleCompactionFailedSummaryReleasesQueuedPrompt(t *testing.T) {
	s := compaction.Scenario(t, "a failed idle summary releases a queued message without running its tool")
	s.Given().Env("CARETZ_IDLE_COMPACTION_AFTER", "250ms").
		Env("CARETZ_IDLE_COMPACTION_MIN_TOKENS", "1").
		Env("CARETZ_KEEP_RECENT_TOKENS", "10").
		Env("CARETZ_SUMMARY_TOKENS", "64").
		Model(story.Replies("Original investigation")).
		Model(story.Replies("Recent answer"))
	release := make(chan struct{})
	releaseAnswer := make(chan struct{})
	attempt := fakellm.Call("Write", `{"file_path":"idle-tool-ran","content":"unexpected"}`)
	attempt.Summary, attempt.Wait = true, release
	s.LLM.Push(attempt, fakellm.Turn{Text: "I can still answer", Wait: releaseAnswer})
	s.When().UseACP("I send a message while the idle summary is in progress", func(env *harness.Env) *harness.Result {
		client := env.StartACP()
		client.Call("initialize", map[string]any{"protocolVersion": 1})
		id := client.Call("session/new", map[string]any{"cwd": env.WorkDir(), "mcpServers": []any{}})["sessionId"]
		prompt := func(text string) map[string]any {
			return map[string]any{"sessionId": id, "prompt": []any{map[string]any{"type": "text", "text": text}}}
		}
		client.Call("session/prompt", prompt(strings.Repeat("original investigation details ", 250)))
		client.Call("session/prompt", prompt("What did you find?"))
		waitNotice := func(text string) {
			client.Update("agent_thought_chunk", func(update map[string]any) bool {
				return strings.Contains(fmt.Sprint(update["content"]), text)
			})
		}
		waitNotice("Compacting context")
		cancelled := client.Send("session/prompt", prompt("Cancel this queued prompt"))
		waitNotice("your message is queued.")
		client.Call("session/cancel", map[string]any{"sessionId": id})
		if result, _ := client.Response(cancelled)["result"].(map[string]any); result["stopReason"] != "cancelled" {
			t.Fatalf("queued request did not cancel: %v", result)
		}
		queued := client.Send("session/prompt", prompt("Answer with the original context"))
		client.Update("agent_thought_chunk", func(map[string]any) bool {
			return strings.Count(client.AgentThought(), "your message is queued.") == 2
		})
		close(release)
		waitNotice("Idle compaction failed")
		client.Update("user_message_chunk", func(update map[string]any) bool {
			return strings.Contains(fmt.Sprint(update["content"]), "Answer with the original context")
		})
		active := client.Response(client.Send("session/prompt", prompt("Arrives during the normal turn")))
		if problem, _ := active["error"].(map[string]any); problem["code"] != float64(-32000) {
			t.Fatalf("prompt arriving after compaction did not get the active-prompt error: %v", active)
		}
		if got := strings.Count(client.AgentThought(), "your message is queued."); got != 2 {
			t.Fatalf("got %d queued notices for two prompts that arrived during compaction", got)
		}
		close(releaseAnswer)
		if response := client.Response(queued); response["error"] != nil {
			t.Fatalf("queued request failed: %v", response)
		}
		return client.Close().Success()
	})
	s.Then().RequestCount(4).Missing("idle-tool-ran").That("the queued request uses the original conversation", func(s *story.Story) error {
		body := s.LLM.Request(3).Raw
		if !bytes.Contains(body, []byte("original investigation details")) || !bytes.Contains(body, []byte("Answer with the original context")) {
			return fmt.Errorf("queued request did not retain the original conversation")
		}
		return nil
	})
}

func TestInteractiveTUICompactsWhileIdle(t *testing.T) {
	s := compaction.Scenario(t, "an open terminal session reports idle compaction once")
	s.Given().Env("CARETZ_IDLE_COMPACTION_AFTER", "250ms").
		Env("CARETZ_IDLE_COMPACTION_MIN_TOKENS", "1").
		Env("CARETZ_KEEP_RECENT_TOKENS", "10").
		Env("CARETZ_SUMMARY_TOKENS", "64").
		Model(story.Replies("Older results")).
		Model(story.Replies("Recent answer")).
		Model(story.Summarizes("Saved terminal summary"))
	s.When().UseTUI("I leave an interactive terminal session open until it saves a summary",
		strings.Repeat("original investigation details ", 250)+"\nWhat did you find?\n", func() bool {
			path := filepath.Join(s.Env.ConfigRoot, "sessions", "tui", "idle-terminal", "context.jsonpl")
			log, _ := os.ReadFile(path)
			return bytes.Contains(log, []byte("Saved terminal summary"))
		}, "-s", "idle-terminal")
	s.Then().Succeeds().RequestCount(3).Stderr(story.Contains("Compacted while idle")).That("the terminal prints just one compaction notice", func(s *story.Story) error {
		if strings.Count(s.Res.Stderr, "Compacted while idle") != 1 || strings.Contains(s.Res.Stderr, "Compacted context:") {
			return fmt.Errorf("unexpected compaction notices: %s", s.Res.Stderr)
		}
		return nil
	})
}
