package context

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

func TestReasoningReplayCompactionAndRestore(t *testing.T) {
	for _, protocol := range []string{llm.ProtocolChatCompletions, llm.ProtocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			testReasoningReplayCompactionAndRestore(t, protocol)
		})
	}
}

func testReasoningReplayCompactionAndRestore(t *testing.T, protocol string) {
	store, _, cleanup := setupContextSessionStore(t)
	defer cleanup()
	const channel = "ch-1"
	const base = "https://model.test/v1"
	recorder := func(mode string, budget int) func([]llm.Message) []llm.Message {
		p := llm.NewOpenAIProviderWithOptions("", base, "model", llm.OpenAIProviderOptions{
			Protocol:        protocol,
			ReasoningReplay: llm.ReasoningReplayOptions{Mode: mode, Budget: budget},
		})
		return func(messages []llm.Message) []llm.Message { return llm.ReplayMessages(p, messages) }
	}
	appendThinkingTurn := func(user, reply, thinking string) {
		t.Helper()
		if err := store.AppendUserMessage(eventing.NewLLMUserMessage(channel, "parent", 0, llm.Message{Role: llm.RoleUser, Content: user})); err != nil {
			t.Fatal(err)
		}
		msg := llm.Message{Role: llm.RoleAssistant, Content: reply, Reasoning: &llm.ChatReasoning{
			Source: fmt.Sprintf("%x", sha256.Sum256([]byte(base+"/chat/completions"))),
			Model:  "model", Content: &thinking,
		}}
		if protocol == llm.ProtocolResponses {
			raw, err := json.Marshal(map[string]string{"type": "reasoning", "encrypted_content": strings.Repeat(thinking, 10)})
			if err != nil {
				t.Fatal(err)
			}
			msg.ResponsesReasoning = &llm.ResponsesReasoning{
				Source: fmt.Sprintf("%x", sha256.Sum256([]byte(base+"/responses"))),
				Model:  "model", ReportedTokens: 1600,
				Items: []llm.ResponsesReplayItem{{Reasoning: raw}, {Text: &reply}},
			}
			msg.Reasoning = nil
		}
		if _, err := store.AppendAgentResponse(eventing.NewLLMAgentResponse(channel, "parent", 0, msg, llm.Usage{}, 0)); err != nil {
			t.Fatal(err)
		}
	}
	appendThinkingTurn("older user", "older answer", strings.Repeat("secret older thinking ", 220))
	appendThinkingTurn("latest user", "latest answer", strings.Repeat("secret latest thinking ", 220))
	cm := NewCompactionManager(store, 2400, 100, 200, "")
	cm.SetReasoningReplay(recorder(llm.ReplayCurrentTurn, 0))
	messages, err := cm.RestoreContext(channel)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 4 || messages[1].ReasoningTokens() == 0 || messages[3].ReasoningTokens() == 0 {
		t.Fatal("reasoning metadata did not survive session restore")
	}
	baseTokens := estimateTokens(llm.ReplayMessages(nil, messages), nil, 0)
	if got, want := cm.EstimateRawTokens(messages, nil), baseTokens+messages[3].ReasoningTokens(); got != want {
		t.Fatalf("current-turn estimate = %d, want %d", got, want)
	}
	pending := append(messages, llm.Message{Role: llm.RoleUser})
	if cm.IsCompactionRequired(pending, nil) {
		t.Fatal("reasoning from previous turns should not trigger preflight compaction")
	}
	prompt, err := cm.GetSummaryPromptEventWithActiveRequest(channel, "parent", 0, "", "next user", true)
	if err != nil || prompt != nil {
		t.Fatalf("outgoing reasoning affected the keep-recent budget: %v, %v", prompt, err)
	}
	cm.SetReasoningReplay(recorder(llm.ReplayAll, 0))
	if !cm.IsCompactionRequired(messages, nil) {
		t.Fatal("long replay should trigger compaction")
	}
	cm.SetReasoningReplay(recorder(llm.ReplayAll, 20))
	if got, want := cm.EstimateRawTokens(messages, nil), baseTokens+messages[3].ReasoningTokens(); got != want {
		t.Fatalf("budgeted estimate = %d, want %d", got, want)
	}
	prompt, err = cm.GetSummaryPromptEvent(channel, "parent", 0, "")
	if err != nil || prompt == nil {
		t.Fatalf("expected a summary prompt, got %v, error %v", prompt, err)
	}
	var plan eventing.SummaryPrompt
	if err := json.Unmarshal([]byte(prompt.Payload), &plan); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plan.Prompt, "secret") || !strings.Contains(plan.Prompt, "older answer") {
		t.Fatalf("unexpected summary prompt: %s", plan.Prompt)
	}
	if err := store.AppendUserMessage(prompt); err != nil {
		t.Fatal(err)
	}
	summaryMessage := messages[3]
	summaryMessage.Content = "summary"
	summary := eventing.NewLLMAgentSummaryResponseWithMetadata(channel, "parent", 0,
		summaryMessage, llm.Usage{}, 0,
		plan.CompactionScope, plan.ActiveUserVersion, plan.CoversThroughVersion)
	var savedSummary eventing.LLMAgentResponse
	if err := json.Unmarshal([]byte(summary.Payload), &savedSummary); err != nil {
		t.Fatal(err)
	}
	if savedSummary.Message.ReasoningTokens() != 0 {
		t.Fatal("summary persisted replay metadata")
	}
	if _, err := store.AppendAgentResponse(summary); err != nil {
		t.Fatal(err)
	}
	// A smaller replay estimate after switching models must not resurrect history.
	cm.SetReasoningReplay(recorder(llm.ReplayOff, 0))
	restored, err := cm.RestoreContext(channel)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 3 || restored[0].Content != "latest user" || restored[1].ReasoningTokens() == 0 || !restored[2].Synthetic {
		t.Fatalf("unexpected compacted context: %q", messagesContent(restored))
	}
}

// Both managers start with no replay and go back to it when replay is unset,
// so estimates never count reasoning the provider won't send.
func TestManagersDefaultToNoReasoningReplay(t *testing.T) {
	thinking := strings.Repeat("thinking ", 200)
	messages := []llm.Message{
		{Role: llm.RoleUser, Content: "hi"},
		{Role: llm.RoleAssistant, Content: "ok", Reasoning: &llm.ChatReasoning{Content: &thinking}},
	}
	replayAll := func(m []llm.Message) []llm.Message { return m }
	for name, manager := range map[string]Manager{
		"compaction": NewCompactionManager(nil, 100000, 100, 200, ""),
		"disabled":   NewDisabledManager(nil, 100000, 100, 200, ""),
	} {
		t.Run(name, func(t *testing.T) {
			base := estimateTokens(llm.ReplayMessages(nil, messages), nil, 0)
			if got := manager.EstimateRawTokens(messages, nil); got != base {
				t.Fatalf("default estimate = %d, want %d", got, base)
			}
			manager.SetReasoningReplay(replayAll)
			if got := manager.EstimateRawTokens(messages, nil); got <= base {
				t.Fatalf("replayed estimate = %d, want more than %d", got, base)
			}
			manager.SetReasoningReplay(nil)
			if got := manager.EstimateRawTokens(messages, nil); got != base {
				t.Fatalf("estimate after unset = %d, want %d", got, base)
			}
		})
	}
}
