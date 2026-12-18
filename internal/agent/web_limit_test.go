package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

type webLimitTestClient struct {
	calls atomic.Int32
}

func (c *webLimitTestClient) Do(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(`{"web":{"results":[]}}`)),
	}, nil
}

func webLimitTestRegistry(client *webLimitTestClient) *tools.Registry {
	return &tools.Registry{
		ToolConfig:        tools.Config{"webSearch": {"maxPerTurn": 1}},
		BraveSearchAPIKey: "test",
		HTTPClient:        client,
	}
}

func webLimitToolResponse(call llm.ToolCall) llm.Response {
	return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}}
}

func webLimitSearch(id string) llm.Response {
	return webLimitToolResponse(llm.ToolCall{ID: id, Name: "WebSearch", Arguments: `{"query":"Go"}`})
}

func expectWebLimitToolResult(messages []llm.Message, want string) error {
	last := messages[len(messages)-1]
	if last.Role != llm.RoleTool || !strings.Contains(last.Content, want) {
		return fmt.Errorf("last message = %+v, want tool result containing %q", last, want)
	}
	return nil
}

func TestAgentLoopRunInstallsFreshWebSearchBudget(t *testing.T) {
	client := &webLimitTestClient{}
	provider := &asyncSubagentProvider{chat: func(_ context.Context, messages []llm.Message) (llm.Response, error) {
		last := messages[len(messages)-1]
		switch {
		case last.Role == llm.RoleUser:
			return webLimitSearch(last.Content + "-search"), nil
		case last.ToolCallID == "first-search" || last.ToolCallID == "second-search":
			return webLimitSearch(last.ToolCallID + "-blocked"), expectWebLimitToolResult(messages, "[0 web searches left this turn]")
		default:
			return asyncTestResponse("done"), expectWebLimitToolResult(messages, "web search limit reached (1 this turn)")
		}
	}}
	session := newBackgroundSessionWithRegistry(t, provider, nil, nil, webLimitTestRegistry(client))
	for i, prompt := range []string{"first", "second"} {
		resp, err := session.AgentLoop.Run(t.Context(), AgentTurn{
			OriginatorID:            session.ChannelID(),
			ParentOriginatorID:      "parent",
			ParentOriginatorVersion: uint64(i + 1),
			Message:                 llm.Message{Role: llm.RoleUser, Content: prompt},
		})
		if err != nil {
			t.Fatalf("turn %q: %v", prompt, err)
		}
		if resp == nil || resp.Content != "done" {
			t.Fatalf("turn %q response = %#v, want done", prompt, resp)
		}
	}
	if got := client.calls.Load(); got != 2 {
		t.Errorf("provider requests = %d, want one per turn", got)
	}
}

func TestWebSearchBudgetResetsOnNextTurn(t *testing.T) {
	client := &webLimitTestClient{}
	var calls int
	parent := &asyncSubagentProvider{chat: func(_ context.Context, messages []llm.Message) (llm.Response, error) {
		calls++
		switch calls {
		case 1, 4:
			return webLimitSearch(fmt.Sprintf("search-%d", calls)), nil
		case 2:
			if err := expectWebLimitToolResult(messages, "[0 web searches left this turn]"); err != nil {
				return llm.Response{}, err
			}
			return webLimitSearch("blocked"), nil
		case 3:
			return asyncTestResponse("first turn done"), expectWebLimitToolResult(messages, "web search limit reached (1 this turn)")
		default:
			return asyncTestResponse("next turn done"), expectWebLimitToolResult(messages, "[0 web searches left this turn]")
		}
	}}
	session := newBackgroundSessionWithRegistry(t, parent, nil, nil, webLimitTestRegistry(client))
	for _, prompt := range []string{"search twice", "search again"} {
		if _, err := session.Call(t.Context(), prompt); err != nil {
			t.Fatal(err)
		}
	}
	if got := client.calls.Load(); got != 2 {
		t.Errorf("provider requests = %d, want one per turn", got)
	}
}

func TestWebSearchBudgetIsIndependentForSubagents(t *testing.T) {
	for _, mode := range []string{"foreground", "background"} {
		t.Run(mode, func(t *testing.T) {
			client := &webLimitTestClient{}
			subagentCall := backgroundToolCall(t, "search")
			if mode == "foreground" {
				subagentCall.Arguments = `{"agent":"search","task":"find callers"}`
			}
			const childResult = "child used its own search budget"
			const blocked = "web search limit reached (1 this turn)"
			var childCalls int
			child := &asyncSubagentProvider{chat: func(_ context.Context, messages []llm.Message) (llm.Response, error) {
				childCalls++
				switch childCalls {
				case 1:
					return webLimitSearch("child-search"), nil
				case 2:
					if err := expectWebLimitToolResult(messages, "[0 web searches left this turn]"); err != nil {
						return llm.Response{}, err
					}
					return webLimitSearch("child-blocked"), nil
				default:
					return asyncTestResponse(childResult), expectWebLimitToolResult(messages, blocked)
				}
			}}
			var parentCalls int
			parent := &asyncSubagentProvider{chat: func(_ context.Context, messages []llm.Message) (llm.Response, error) {
				parentCalls++
				switch parentCalls {
				case 1:
					return webLimitSearch("parent-search"), nil
				case 2:
					if err := expectWebLimitToolResult(messages, "[0 web searches left this turn]"); err != nil {
						return llm.Response{}, err
					}
					return webLimitToolResponse(subagentCall), nil
				case 3:
					want := childResult
					if mode == "background" {
						want = "started in the background"
					}
					if err := expectWebLimitToolResult(messages, want); err != nil {
						return llm.Response{}, err
					}
					return webLimitSearch("parent-blocked"), nil
				case 4:
					return asyncTestResponse("parent done"), expectWebLimitToolResult(messages, blocked)
				default:
					return asyncTestResponse("background report received"), nil
				}
			}}
			session := newBackgroundSessionWithRegistry(t, parent, child, map[string]string{"search": readOnlyAgent}, webLimitTestRegistry(client))
			completed := subscribeAsyncTest(t, session, eventing.AsyncRunCompleted)
			if _, err := session.Call(t.Context(), "search and ask a subagent to search"); err != nil {
				t.Fatal(err)
			}
			if mode == "background" {
				awaitAsyncResult(t, completed, "succeeded")
				if got := onlySubagentRun(t, session).Result; got != childResult {
					t.Errorf("background result = %q, want %q", got, childResult)
				}
			}
			if got := client.calls.Load(); got != 2 {
				t.Errorf("provider requests = %d, want one per agent", got)
			}
		})
	}
}
