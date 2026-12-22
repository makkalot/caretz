package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

// ResponsesReasoning stores the ordered items of one assistant response.
// The API reports a single reasoning token total for the whole response, so
// the items are counted and evicted together.
type ResponsesReasoning struct {
	Source         string                `json:"source"`
	Model          string                `json:"model"`
	Items          []ResponsesReplayItem `json:"items"`
	ReportedTokens int                   `json:"reported_tokens,omitempty"`
}

type ResponsesReplayItem struct {
	Reasoning json.RawMessage `json:"reasoning,omitempty"`
	Text      *string         `json:"text,omitempty"`
	ToolCall  bool            `json:"tool_call,omitempty"`
}

func (r *ResponsesReasoning) Tokens() int {
	if r == nil {
		return 0
	}
	return max(0, r.ReportedTokens)
}

func (r *ResponsesReasoning) Clone() *ResponsesReasoning {
	if r == nil {
		return nil
	}
	copy := *r
	copy.Items = slices.Clone(r.Items)
	for i := range copy.Items {
		item := &copy.Items[i]
		item.Reasoning = slices.Clone(item.Reasoning)
		if item.Text != nil {
			item.Text = stringPointer(*item.Text)
		}
	}
	return &copy
}

func (r *ResponsesReasoning) input(msg Message) []responsesInputItem {
	var input []responsesInputItem
	var text strings.Builder
	callIndex := 0
	for _, item := range r.Items {
		switch {
		case item.ToolCall && callIndex < len(msg.ToolCalls):
			input = append(input, responsesCallInput(msg.ToolCalls[callIndex]))
			callIndex++
		case item.Text != nil:
			text.WriteString(*item.Text)
			input = append(input, responsesInputItem{Type: "message", Role: "assistant", Content: item.Text})
		case len(item.Reasoning) > 0:
			// Session data must not supply arbitrary input item types.
			var fields map[string]json.RawMessage
			if json.Unmarshal(item.Reasoning, &fields) == nil && string(fields["type"]) == `"reasoning"` {
				input = append(input, responsesInputItem{Type: "reasoning", rawReasoning: item.Reasoning})
			}
		}
	}
	if text.String() != msg.Content || callIndex != len(msg.ToolCalls) {
		return nil
	}
	return input
}

func responsesCallInput(tc ToolCall) responsesInputItem {
	return responsesInputItem{Type: "function_call", CallID: tc.ID, Name: tc.Name, Args: sanitizeToolArgumentsForReplay(tc.Arguments)}
}

func (p *openAIProvider) responsesReplayEnabled() bool {
	return p.reasoningReplay.Mode == ReplayCurrentTurn || p.reasoningReplay.Mode == ReplayAll
}

func responsesReplayInclude(raw json.RawMessage) (json.RawMessage, error) {
	const encrypted = "reasoning.encrypted_content"
	var entries []string
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, fmt.Errorf("merge Responses params.include: %w", err)
		}
	}
	var include []string
	for _, entry := range append(entries, encrypted) {
		if !slices.Contains(include, entry) {
			include = append(include, entry)
		}
	}
	return json.Marshal(include)
}

func requestHasReasoning(payload any) bool {
	switch request := payload.(type) {
	case chatCompletionParams:
		return hasChatReasoning(request.Messages)
	case responsesRequest:
		for _, item := range request.Input {
			if item.rawReasoning != nil {
				return true
			}
		}
	}
	return false
}

func hasResponsesMessage(items []json.RawMessage) bool {
	for _, raw := range items {
		var header struct{ Type string }
		if json.Unmarshal(raw, &header) == nil && header.Type == "message" {
			return true
		}
	}
	return false
}

func responsesTextItem(text string) json.RawMessage {
	// Quote through encoding/json so streamed control characters stay valid JSON.
	quoted, _ := json.Marshal(text)
	return json.RawMessage(`{"type":"message","content":[{"type":"output_text","text":` + string(quoted) + `}]}`)
}

func (p *openAIProvider) readResponsesJSON(ctx context.Context, resp *http.Response, start time.Time, onDelta func(string)) (Response, error) {
	var output responsesOutput
	if err := json.NewDecoder(resp.Body).Decode(&output); err != nil {
		return Response{}, fmt.Errorf("decode Responses API response: %w", err)
	}
	switch output.Status {
	case "failed":
		return Response{}, streamAPIError(output.Error.Code, output.Error.Message)
	case "incomplete":
		return Response{}, fmt.Errorf("response incomplete: %s", output.IncompleteDetails.Reason)
	}
	result, err := p.responsesResult(resp, output.Output, fromOpenAIResponseUsage(output.Usage), "", "")
	if err != nil {
		return Response{}, err
	}
	if onDelta != nil && result.Content != "" {
		onDelta(result.Content)
	}
	if handler := ReasoningHandlerFromContext(ctx); handler != nil && result.ReasoningSummary != "" {
		handler(ReasoningUpdate{Text: result.ReasoningSummary, Done: true})
	}
	result.Timing = Timing{Start: start, End: time.Now()}
	return result, nil
}

func (p *openAIProvider) responsesResult(resp *http.Response, output []json.RawMessage, usage Usage, streamedText, streamedSummary string) (Response, error) {
	var text strings.Builder
	var summaries []string
	var layout []ResponsesReplayItem
	var calls []ToolCall
	hasReasoning, hasText := false, false
	for _, raw := range output {
		var item responsesOutputItem
		if err := json.Unmarshal(raw, &item); err != nil {
			return Response{}, fmt.Errorf("decode Responses API output item: %w", err)
		}
		switch item.Type {
		case "reasoning":
			hasReasoning = true
			layout = append(layout, ResponsesReplayItem{Reasoning: raw})
			for _, summary := range item.Summary {
				if strings.TrimSpace(summary.Text) != "" {
					summaries = append(summaries, summary.Text)
				}
			}
		case "message":
			var part strings.Builder
			for _, content := range item.Content {
				if content.Type == "output_text" {
					part.WriteString(content.Text)
				}
			}
			hasText = true
			text.WriteString(part.String())
			layout = append(layout, ResponsesReplayItem{Text: stringPointer(part.String())})
		case "function_call":
			id := item.CallID
			if id == "" {
				id = item.ID
			}
			calls = append(calls, ToolCall{ID: id, Name: item.Name, Arguments: item.Arguments})
			layout = append(layout, ResponsesReplayItem{ToolCall: true})
		}
	}
	msg := Message{Role: RoleAssistant, Content: text.String(), ToolCalls: calls}
	if !hasText && streamedText != "" {
		msg.Content = streamedText
		layout = append([]ResponsesReplayItem{{Text: stringPointer(streamedText)}}, layout...)
	}
	if hasReasoning {
		msg.ResponsesReasoning = &ResponsesReasoning{
			Source: p.responseSource(resp), Model: p.model, Items: layout, ReportedTokens: int(usage.ReasoningTokens),
		}
	}
	summary := strings.Join(summaries, "\n")
	if summary == "" {
		summary = streamedSummary
	}
	return Response{Content: msg.Content, ToolCalls: calls, Usage: usage, Message: msg, ReasoningSummary: strings.TrimSpace(summary)}, nil
}
