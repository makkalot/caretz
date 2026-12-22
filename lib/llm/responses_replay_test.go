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

func TestResponsesReplayCapturesOrderedOutput(t *testing.T) {
	first := `{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"checked"}],"encrypted_content":"` +
		strings.Repeat("x", 4000) + `","status":"completed"}`
	second := `{"type":"reasoning","id":"rs_2","summary":[],"encrypted_content":"opaque"}`
	message := `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Checking."}]}`
	call := `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"Read","arguments":"{}"}`
	const usage = `{"output_tokens":20,"output_tokens_details":{"reasoning_tokens":17}}`
	for _, wire := range []string{"json", "completed output", "indexed output items", "indexed text delta", "ChatGPT plan"} {
		t.Run(wire, func(t *testing.T) {
			transport := reasoningTestTransport(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path != "/v1/responses" {
					t.Errorf("path = %q", req.URL.Path)
				}
				if wire == "json" {
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"status":"completed","output":[%s],"usage":%s}`, strings.Join([]string{first, message, second, call}, ","), usage)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				if wire == "indexed output items" || wire == "indexed text delta" {
					for i, item := range []string{call, second, message, first} {
						if i == 2 && wire == "indexed text delta" {
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"output_index\":1,\"delta\":\"Checking.\"}\n\n")
							continue
						}
						_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":%s}\n\n", 3-i, item)
					}
					_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":%s}}\n\n", usage)
					return
				}
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"output\":[%s],\"usage\":%s}}\n\n", strings.Join([]string{first, message, second, call}, ","), usage)
			})
			p := NewOpenAIProviderWithOptions("", "https://model.test/v1", "model", OpenAIProviderOptions{
				Protocol: ProtocolResponses, ChatGPTPlan: wire == "ChatGPT plan", HTTPClient: &http.Client{Transport: transport},
			}).(*openAIProvider)
			history := []Message{{Role: RoleUser, Content: "Check it."}}
			resp, err := p.ChatContext(t.Context(), "", history, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Content != "Checking." || resp.ReasoningSummary != "checked" || len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "call_1" {
				t.Fatalf("unexpected response: %+v", resp)
			}
			if got := resp.Message.ReasoningTokens(); got != 17 {
				t.Fatalf("reasoning cost = %d, want 17 for both items together", got)
			}
			history = append(history, resp.Message, Message{Role: RoleTool, ToolCallID: "call_1", Content: "found"})
			params := p.responseNewParams("", history, nil)
			body, err := p.requestBody(params)
			if err != nil {
				t.Fatal(err)
			}
			var request struct{ Input []json.RawMessage }
			if err := json.Unmarshal(body, &request); err != nil {
				t.Fatal(err)
			}
			var types []string
			for _, raw := range request.Input {
				var item struct{ Type string }
				if err := json.Unmarshal(raw, &item); err != nil {
					t.Fatal(err)
				}
				types = append(types, item.Type)
			}
			if !slices.Equal(types, []string{"message", "reasoning", "message", "reasoning", "function_call", "function_call_output"}) {
				t.Fatalf("input order = %v", types)
			}
			if string(request.Input[1]) != first || string(request.Input[3]) != second {
				t.Fatal("request did not preserve the received reasoning items")
			}
			next := p.toResponsesInput(append(history, Message{Role: RoleAssistant, Content: "done"}))
			if !reflect.DeepEqual(next[:len(params.Input)], params.Input) {
				t.Fatal("next request changed the shared input prefix")
			}
		})
	}
}

func TestResponsesReplayRequestParams(t *testing.T) {
	for _, tc := range []struct {
		name, mode, include, store, wantInclude, wantStore string
		plan                                               bool
	}{
		{name: "default", wantInclude: `["reasoning.encrypted_content"]`, wantStore: "false"},
		{name: "explicit params", mode: ReplayAll, include: `["file_search_call.results","reasoning.encrypted_content","file_search_call.results"]`, store: "true", wantInclude: `["file_search_call.results","reasoning.encrypted_content"]`, wantStore: "true"},
		{name: "off", mode: ReplayOff},
		{name: "off with params", mode: ReplayOff, include: `["file_search_call.results","file_search_call.results"]`, store: "true", wantInclude: `["file_search_call.results","file_search_call.results"]`, wantStore: "true"},
		{name: "ChatGPT plan", plan: true, include: `["file_search_call.results"]`, wantInclude: `["file_search_call.results","reasoning.encrypted_content"]`, wantStore: "false"},
		{name: "ChatGPT plan off", plan: true, mode: ReplayOff, wantStore: "false"},
		{name: "ChatGPT plan explicit store", plan: true, store: "true", wantInclude: `["reasoning.encrypted_content"]`, wantStore: "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := map[string]json.RawMessage{}
			if tc.include != "" {
				params["include"] = json.RawMessage(tc.include)
			}
			if tc.store != "" {
				params["store"] = json.RawMessage(tc.store)
			}
			p := NewOpenAIProviderWithOptions("", "", "model", OpenAIProviderOptions{
				Protocol: ProtocolResponses, ChatGPTPlan: tc.plan, ReasoningReplay: ReasoningReplayOptions{Mode: tc.mode}, Params: params,
			}).(*openAIProvider)
			raw, err := p.requestBody(p.responseNewParams("", nil, nil))
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Fatal(err)
			}
			if got := string(body["include"]); got != tc.wantInclude {
				t.Errorf("include = %s, want %s", got, tc.wantInclude)
			}
			if got := string(body["store"]); got != tc.wantStore {
				t.Errorf("store = %s, want %s", got, tc.wantStore)
			}
		})
	}
}

func TestResponsesReplayHistoryScopeAndBudget(t *testing.T) {
	newProvider := func(endpoint, model, mode string, budget int) *openAIProvider {
		return NewOpenAIProviderWithOptions("", endpoint, model, OpenAIProviderOptions{
			Protocol: ProtocolResponses, ReasoningReplay: ReasoningReplayOptions{Mode: mode, Budget: budget},
		}).(*openAIProvider)
	}
	const endpoint = "https://model.test/v1"
	p := newProvider(endpoint, "model", "", 10)
	reasoning := func(tokens int) Message {
		return Message{Role: RoleAssistant, ResponsesReasoning: &ResponsesReasoning{
			Source: p.reasoningSource, Model: p.model, ReportedTokens: tokens,
			Items: []ResponsesReplayItem{{Reasoning: json.RawMessage(`{"type":"reasoning","encrypted_content":"` + strings.Repeat("x", 1000) + `"}`)}},
		}}
	}
	history := []Message{{Role: RoleUser}, reasoning(3), reasoning(3), reasoning(5), {Role: RoleUser, Synthetic: true}, reasoning(0)}
	check := func(provider Provider, messages []Message, want ...int) {
		t.Helper()
		var got []int
		for i, msg := range ReplayMessages(provider, messages) {
			if msg.ResponsesReasoning != nil {
				got = append(got, i)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("reasoning retained at %v, want %v", got, want)
		}
	}
	check(p, history, 3, 5)
	check(p, append(history, reasoning(99)), 6)
	withNextTurn := append(history, Message{Role: RoleUser})
	check(p, withNextTurn)
	check(newProvider(endpoint, "model", ReplayAll, 0), withNextTurn, 1, 2, 3, 5)
	check(newProvider(endpoint, "deepseek", "", 0), history)
	check(newProvider(endpoint+"/other", "model", ReplayAll, 0), history)
	check(newProvider(endpoint, "model", ReplayOff, 0), history)
	check(nil, history)
	var old Message
	if err := json.Unmarshal([]byte(`{"Role":"assistant","Content":"legacy"}`), &old); err != nil {
		t.Fatal(err)
	}
	check(p, []Message{old})
}

func TestResponsesReplayDoesNotFollowRedirect(t *testing.T) {
	client := &http.Client{Transport: reasoningTestTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "original.test" {
			t.Errorf("replay redirected to %s", r.URL)
		}
		w.Header().Set("Location", "https://redirected.test/v1/responses")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})}
	p := NewOpenAIProviderWithOptions("", "https://original.test/v1", "model", OpenAIProviderOptions{
		Protocol: ProtocolResponses, HTTPClient: client, MaxAttempts: 1,
	}).(*openAIProvider)
	history := []Message{{Role: RoleAssistant, ResponsesReasoning: &ResponsesReasoning{
		Source: p.reasoningSource, Model: p.model, Items: []ResponsesReplayItem{
			{Reasoning: json.RawMessage(`{"type":"reasoning","encrypted_content":"opaque"}`)},
		},
	}}}
	if _, err := p.ChatContext(t.Context(), "", history, nil, nil); err == nil {
		t.Fatal("wanted a redirect error")
	}
}
