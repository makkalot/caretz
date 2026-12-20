package llm

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

const (
	ReplayOff         = "off"
	ReplayCurrentTurn = "current-turn"
	ReplayAll         = "all"
)

type ReasoningReplayOptions struct {
	Mode   string
	Budget int
	Local  bool
}

func IsDeepSeek(model string) bool {
	return strings.Contains(strings.ToLower(model), "deepseek")
}

func DefaultReasoningReplay(model string) string {
	if IsDeepSeek(model) {
		return ReplayAll
	}
	return ReplayCurrentTurn
}

// ChatReasoning holds the original Chat Completions fields. Source identifies
// the request URL without persisting user info or query parameters in plaintext.
type ChatReasoning struct {
	Source  string  `json:"source"`
	Model   string  `json:"model"`
	Text    *string `json:"reasoning,omitempty"`
	Content *string `json:"reasoning_content,omitempty"`
}

func (r *ChatReasoning) Tokens() int {
	if r == nil {
		return 0
	}
	total := 0
	for _, field := range []*string{r.Text, r.Content} {
		if field != nil {
			total += (len(*field) + 2) / 3
		}
	}
	return total
}

func endpointIdentity(endpoint string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint)))
}

func reasoningText(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

type reasoningStreamField struct {
	strings.Builder
	present bool
}

func (f *reasoningStreamField) add(text *string) {
	if text != nil {
		f.present = true
		f.WriteString(*text)
	}
}

func (f *reasoningStreamField) text() *string {
	if !f.present {
		return nil
	}
	return stringPointer(f.String())
}

func hasChatReasoning(messages []chatMessage) bool {
	for _, msg := range messages {
		if msg.Reasoning != nil || msg.ReasoningContent != nil {
			return true
		}
	}
	return false
}

func (p *openAIProvider) receivedReasoning(resp *http.Response, reasoning, content *string) *ChatReasoning {
	if reasoning == nil && content == nil {
		return nil
	}
	source := p.reasoningSource
	if resp.Request != nil {
		source = endpointIdentity(resp.Request.URL.String())
	}
	return &ChatReasoning{Source: source, Model: p.model, Text: reasoning, Content: content}
}

// ReplayMessages is the view of history used for both requests and estimates.
func ReplayMessages(provider Provider, messages []Message) []Message {
	p, _ := provider.(*openAIProvider)
	return p.replayMessages(messages)
}

func (p *openAIProvider) replayMessages(messages []Message) []Message {
	var mode string
	if p != nil && p.protocol != ProtocolResponses {
		mode = p.reasoningReplay.Mode
	}
	start := len(messages)
	switch mode {
	case ReplayAll:
		start = 0
	case ReplayCurrentTurn:
		for start > 0 {
			msg := messages[start-1]
			if msg.Role == RoleUser && !msg.Synthetic {
				break
			}
			start--
		}
	}

	result := messages
	copied := false
	setReasoning := func(i int, reasoning *ChatReasoning) {
		if !copied {
			result = slices.Clone(messages)
			copied = true
		}
		result[i].Reasoning = reasoning
	}
	var retained []int
	total := 0
	for i, msg := range messages {
		eligible := i >= start && msg.Role == RoleAssistant
		r := msg.Reasoning
		if eligible && msg.Synthetic && mode == ReplayAll && IsDeepSeek(p.model) && r == nil {
			setReasoning(i, &ChatReasoning{Content: stringPointer("")})
		}
		if r == nil {
			continue
		}
		if !eligible || r.Source != p.reasoningSource || r.Model != p.model {
			setReasoning(i, nil)
			continue
		}
		if cost := r.Tokens(); p.reasoningReplay.Budget > 0 && cost > 0 {
			retained = append(retained, i)
			total += cost
			// Walk history in request order to reconstruct budget drops on resume.
			if total > p.reasoningReplay.Budget {
				for len(retained) > 1 && total > p.reasoningReplay.Budget/2 {
					oldest := retained[0]
					retained = retained[1:]
					total -= messages[oldest].Reasoning.Tokens()
					setReasoning(oldest, nil)
				}
			}
		}
	}
	return result
}

func qwenReplayParams(params map[string]json.RawMessage) map[string]json.RawMessage {
	template := make(map[string]json.RawMessage)
	if raw, ok := params["chat_template_kwargs"]; ok {
		if json.Unmarshal(raw, &template) != nil || template == nil {
			return params
		}
		if _, ok := template["preserve_thinking"]; ok {
			return params
		}
	}
	template["preserve_thinking"] = json.RawMessage("true")
	raw, err := json.Marshal(template)
	if err != nil {
		return params
	}
	out := make(map[string]json.RawMessage, len(params)+1)
	maps.Copy(out, params)
	out["chat_template_kwargs"] = raw
	return out
}
