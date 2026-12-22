package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func replayTestMessage(provider *openAIProvider, text string) Message {
	return Message{Role: RoleAssistant, Reasoning: &ChatReasoning{
		Source: provider.reasoningSource, Model: provider.model, Text: &text,
	}}
}

func TestReasoningReplayScope(t *testing.T) {
	const base = "https://model.test/v1"
	source := NewOpenAIProvider("", base, "source").(*openAIProvider)
	history := []Message{
		{Role: RoleUser}, replayTestMessage(source, "old"),
		{Role: RoleUser}, replayTestMessage(source, "new"),
		{Role: RoleTool}, {Role: RoleUser, Synthetic: true, Content: "loop guard note"},
	}
	for _, tt := range []struct {
		name, base, model, protocol, mode string
		want                              []string
	}{
		{"default and loop guard", base, "source", "", "", []string{"new"}},
		{"all", base, "source", "", ReplayAll, []string{"old", "new"}},
		{"off", base, "source", "", ReplayOff, nil},
		{"new model", base, "different", "", ReplayAll, nil},
		{"new endpoint", base + "/other", "source", "", ReplayAll, nil},
		{"Responses", base, "source", ProtocolResponses, ReplayAll, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := NewOpenAIProviderWithOptions("", tt.base, tt.model, OpenAIProviderOptions{
				Protocol: tt.protocol, ReasoningReplay: ReasoningReplayOptions{Mode: tt.mode},
			})
			if got := replayedText(ReplayMessages(p, history)); !slices.Equal(got, tt.want) {
				t.Fatalf("replayed reasoning = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReasoningReplayCurrentTurnContinuesAfterInterrupt(t *testing.T) {
	p := NewOpenAIProvider("", "https://model.test/v1", "source").(*openAIProvider)
	interrupted := Message{Role: RoleAssistant, Synthetic: true, Interrupted: true}
	finished := Message{Role: RoleAssistant, Content: "done"}
	for _, tt := range []struct {
		name string
		end  Message
		want []string
	}{
		{"after an interrupt the next message continues the turn", interrupted, []string{"old", "stopped"}},
		{"after a finished reply the next message starts a turn", finished, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			history := []Message{
				{Role: RoleUser}, replayTestMessage(p, "old"), {Role: RoleTool},
				replayTestMessage(p, "stopped"), {Role: RoleTool}, tt.end,
				{Role: RoleUser, Content: "continue"},
			}
			if got := replayedText(ReplayMessages(p, history)); !slices.Equal(got, tt.want) {
				t.Fatalf("replayed reasoning = %q, want %q", got, tt.want)
			}
		})
	}
}

type plainProvider struct{ Provider }

type replayingProvider struct{ Provider }

func (p replayingProvider) ReplayMessages(messages []Message) []Message {
	return ReplayMessages(p.Provider, messages)
}

// A wrapped provider replays when it forwards ReplayMessages, and replays
// nothing when it doesn't, instead of depending on the concrete type.
func TestReplayMessagesUsesReasoningReplayProvider(t *testing.T) {
	inner := NewOpenAIProviderWithOptions("", "https://model.test/v1", "model", OpenAIProviderOptions{
		ReasoningReplay: ReasoningReplayOptions{Mode: ReplayAll},
	})
	source := inner.(*openAIProvider)
	history := []Message{{Role: RoleUser}, replayTestMessage(source, "kept")}
	for _, tt := range []struct {
		name     string
		provider Provider
		want     []string
	}{
		{"concrete", inner, []string{"kept"}},
		{"forwarding wrapper", replayingProvider{inner}, []string{"kept"}},
		{"wrapper without ReplayMessages", plainProvider{inner}, nil},
		{"nil", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := replayedText(ReplayMessages(tt.provider, history)); !slices.Equal(got, tt.want) {
				t.Fatalf("replayed = %q, want %q", got, tt.want)
			}
		})
	}
}

func replayedText(messages []Message) []string {
	var out []string
	for _, msg := range messages {
		if msg.Reasoning != nil && msg.Reasoning.Text != nil {
			out = append(out, *msg.Reasoning.Text)
		}
	}
	return out
}

func TestReasoningReplayBudgetAndStablePrefix(t *testing.T) {
	for _, budget := range []int{0, 10} {
		t.Run(fmt.Sprint(budget), func(t *testing.T) {
			p := NewOpenAIProviderWithOptions("", "", "mock", OpenAIProviderOptions{
				ReasoningReplay: ReasoningReplayOptions{Budget: budget},
			}).(*openAIProvider)
			history := []Message{{Role: RoleUser}}
			var previous []chatMessage
			chunks := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb", "cccccccccccc", "dddddddddddd", strings.Repeat("x", 60), "eee"}
			budgeted := [][]string{chunks[:1], chunks[:2], chunks[2:3], chunks[2:4], chunks[4:5], chunks[5:]}
			for i, chunk := range chunks {
				history = append(history, replayTestMessage(p, chunk), Message{Role: RoleTool})
				want := chunks[:i+1]
				if budget != 0 {
					want = budgeted[i]
				}
				if got := replayedText(ReplayMessages(p, history)); !slices.Equal(got, want) {
					t.Fatalf("step %d replayed %q, want %q", i, got, want)
				}
				wire := p.chatCompletionParams("system", history, nil).Messages
				if previous != nil && (budget == 0 || i == 1 || i == 3) && !reflect.DeepEqual(wire[:len(previous)], previous) {
					t.Fatalf("step %d changed the request prefix", i)
				}
				previous = wire
			}
		})
	}
}

func TestReasoningReplayDeepSeekSyntheticAndLegacyMessages(t *testing.T) {
	p := NewOpenAIProvider("", "", "DeepSeek-v4").(*openAIProvider)
	msgs := []Message{
		{Role: RoleUser}, replayTestMessage(p, "prior thinking"), {Role: RoleUser},
		{Role: RoleAssistant, Content: "old session without replay metadata"},
		{Role: RoleAssistant, Content: "interrupted", Synthetic: true},
	}
	wire := p.chatCompletionParams("", msgs, nil).Messages
	if reasoningText(wire[1].Reasoning) != "prior thinking" || wire[3].Reasoning != nil || wire[3].ReasoningContent != nil {
		t.Fatalf("unexpected replay fields: %+v", wire)
	}
	if wire[4].ReasoningContent == nil || *wire[4].ReasoningContent != "" {
		t.Fatalf("synthetic message must send empty reasoning_content: %+v", wire[4])
	}
}

func TestReasoningReplayLeavesResponsesAndPlainChatRequestShapes(t *testing.T) {
	p := NewOpenAIProviderWithOptions("", "", "qwen", OpenAIProviderOptions{
		Protocol: ProtocolResponses, ReasoningReplay: ReasoningReplayOptions{Mode: ReplayAll, Local: true},
	}).(*openAIProvider)
	history := []Message{{Role: RoleUser}, replayTestMessage(p, "private text")}
	if got, want := p.responseNewParams("", history, nil), p.responseNewParams("", ReplayMessages(nil, history), nil); !reflect.DeepEqual(got, want) {
		t.Fatal("reasoning altered a Responses request")
	}
	plain := NewOpenAIProvider("", "", "model").(*openAIProvider)
	off := NewOpenAIProviderWithOptions("", "", "model", OpenAIProviderOptions{
		ReasoningReplay: ReasoningReplayOptions{Mode: ReplayOff},
	}).(*openAIProvider)
	history = []Message{{Role: RoleUser}, {Role: RoleAssistant, Content: "plain answer"}, {Role: RoleUser}}
	if got, want := plain.chatCompletionParams("", history, nil), off.chatCompletionParams("", history, nil); !reflect.DeepEqual(got, want) {
		t.Fatal("default replay altered a request without reasoning")
	}
}

func TestReasoningReplayQwenTemplateParams(t *testing.T) {
	for _, tt := range []struct {
		name, model, protocol, mode, params, want string
		local                                     bool
	}{
		{"local default", "QwEn3", "", "", "", `{"preserve_thinking":true}`, true},
		{"merge", "qwen", "", ReplayAll, `{"enable_thinking":true}`, `{"enable_thinking":true,"preserve_thinking":true}`, true},
		{"explicit false", "qwen", "", ReplayAll, `{"preserve_thinking":false}`, `{"preserve_thinking":false}`, true},
		{"hosted", "qwen", "", ReplayAll, "", "", false},
		{"off", "qwen", "", ReplayOff, "", "", true},
		{"other model", "aliased-model", "", ReplayAll, "", "", true},
		{"Responses", "qwen", ProtocolResponses, ReplayAll, "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			params := map[string]json.RawMessage{}
			if tt.params != "" {
				params["chat_template_kwargs"] = json.RawMessage(tt.params)
			}
			p := NewOpenAIProviderWithOptions("", "http://127.0.0.1/v1", tt.model, OpenAIProviderOptions{
				Protocol: tt.protocol, Params: params, ReasoningReplay: ReasoningReplayOptions{Mode: tt.mode, Local: tt.local},
			}).(*openAIProvider)
			if got := string(p.params["chat_template_kwargs"]); got != tt.want {
				t.Errorf("template kwargs = %s, want %s", got, tt.want)
			}
			if got := string(params["chat_template_kwargs"]); got != tt.params {
				t.Errorf("input params were mutated: %s", got)
			}
		})
	}
}

func TestReasoningReplayDoesNotFollowRedirect(t *testing.T) {
	client := &http.Client{Transport: reasoningTestTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "original.test" {
			t.Errorf("replay redirected to %s", r.URL)
		}
		w.Header().Set("Location", "https://redirected.test/v1/chat/completions")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})}
	p := NewOpenAIProviderWithOptions("", "https://original.test/v1", "model", OpenAIProviderOptions{HTTPClient: client}).(*openAIProvider)
	_, err := p.ChatContext(t.Context(), "", []Message{replayTestMessage(p, "private reasoning")}, nil, nil)
	if err == nil {
		t.Fatal("wanted a redirect error")
	}
}
