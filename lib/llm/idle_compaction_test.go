package llm

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestIdleSummaryPreservesWirePrefix(t *testing.T) {
	for _, protocol := range []string{ProtocolChatCompletions, ProtocolResponses} {
		t.Run(protocol, func(t *testing.T) {
			requests := make(chan map[string]json.RawMessage, 2)
			routing := make(chan string, 2)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var fields map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&fields); err != nil {
					t.Errorf("decode request: %v", err)
					http.Error(w, "bad body", http.StatusBadRequest)
					return
				}
				requests <- fields
				routing <- r.Header.Get(chatGPTTurnStateHeader)
				w.Header().Set(chatGPTTurnStateHeader, "sticky-turn")
				w.Header().Set("Content-Type", "text/event-stream")
				if protocol == ProtocolResponses {
					_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"answer\"}]}]}}\n\n")
				} else {
					_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
				}
			}))
			defer server.Close()
			p := NewOpenAIProviderWithOptions("key", server.URL, "deepseek-test", OpenAIProviderOptions{
				Protocol: protocol, ChatGPTPlan: protocol == ProtocolResponses, ReasoningReplay: ReasoningReplayOptions{Mode: ReplayCurrentTurn},
				Params: map[string]json.RawMessage{"tool_choice": json.RawMessage(`"auto"`)},
			}).(*openAIProvider)
			text, reasoning := "earlier step", "cached thinking"
			msg := Message{Role: RoleAssistant, Content: text}
			field := "messages"
			if protocol == ProtocolResponses {
				field = "input"
				msg.ResponsesReasoning = &ResponsesReasoning{Model: p.model, Source: p.reasoningSource, Items: []ResponsesReplayItem{
					{Reasoning: json.RawMessage(`{"type":"reasoning","encrypted_content":"cached thinking"}`)}, {Text: &text},
				}}
			} else {
				msg.Reasoning = &ChatReasoning{Model: p.model, Source: p.reasoningSource, Content: &reasoning}
			}
			var captured CapturedRequest
			ctx := WithRequestCapture(WithTurnState(WithSessionID(contextWithTimeout(t), "session-id")), func(r CapturedRequest) { captured = r })
			_, err := p.ChatContext(ctx, "stable instructions", []Message{{Role: RoleUser, Content: "start"}, msg}, []ToolDefinition{
				{Name: "read", Parameters: map[string]any{"type": "object"}},
				{Name: "write", Parameters: map[string]any{"type": "object"}},
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := captured.Summarize(contextWithTimeout(t), Message{Role: RoleAssistant, Content: "final answer"}, "summarize earlier turns", protocol == ProtocolResponses, 500); err != nil {
				t.Fatal(err)
			}
			normal, summary := <-requests, <-requests
			firstRoute, summaryRoute := <-routing, <-routing
			if firstRoute != "" || (protocol == ProtocolResponses && summaryRoute != "sticky-turn") {
				t.Fatalf("unexpected ChatGPT routing: first=%q summary=%q", firstRoute, summaryRoute)
			}
			var prefix, appended []json.RawMessage
			_ = json.Unmarshal(normal[field], &prefix)
			_ = json.Unmarshal(summary[field], &appended)
			if !strings.Contains(string(normal[field]), "cached thinking") {
				t.Fatalf("normal request did not exercise reasoning replay: %s", normal[field])
			}
			if len(appended) != len(prefix)+2 || !reflect.DeepEqual(prefix, appended[:len(prefix)]) {
				t.Fatalf("serialized history changed: %s", summary[field])
			}
			for _, name := range []string{"tools", "model", "prompt_cache_key", "reasoning", "store"} {
				if string(normal[name]) != string(summary[name]) {
					t.Fatalf("%s changed between the normal request and summary", name)
				}
			}
			if !strings.Contains(string(appended[len(prefix)]), "final answer") ||
				!strings.Contains(string(appended[len(prefix)+1]), "summarize earlier turns") {
				t.Fatal("summary didn't append the final answer and instruction")
			}
			if protocol == ProtocolResponses && string(summary["tool_choice"]) != `"none"` {
				t.Fatal("OpenAI tool use remained enabled")
			}
			if protocol == ProtocolChatCompletions && string(summary["tool_choice"]) != `"auto"` {
				t.Fatal("gateway tool choice changed")
			}
		})
	}
}
