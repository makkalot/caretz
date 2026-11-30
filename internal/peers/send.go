//go:build unix

package peers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/subagents"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

// The SendMessage tool: how a session messages a peer bot, and who may.

func (i *integration) Tools() []tools.Tool {
	return []tools.Tool{{
		Definition: llm.ToolDefinition{
			Name:        ToolName,
			Description: i.toolDescription(),
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"to":      map[string]any{"type": "string", "description": "Name of the peer bot to message."},
					"content": map[string]any{"type": "string", "description": "The complete, self-contained message. The bot does not see this conversation."},
				},
				"required":             []string{"to", "content"},
				"additionalProperties": false,
			},
		},
		Handler: i.sendMessage,
	}}
}

func (i *integration) toolDescription() string {
	var b strings.Builder
	b.WriteString("Send a message to a peer bot: a long-lived agent with its own history in this workspace. ")
	b.WriteString("Returns immediately with a message id. The bot's answer arrives later as a new message in this conversation and you are woken to handle it, so do not wait, poll, or resend.")
	defs, err := i.cfg.Peers()
	if err == nil {
		var lines []string
		for _, def := range defs {
			if def.Name == i.cfg.Self {
				continue
			}
			lines = append(lines, fmt.Sprintf("\n- %s: %s", def.Name, def.Description))
		}
		if len(lines) > 0 {
			b.WriteString("\n\nAvailable bots:")
			b.WriteString(strings.Join(lines, ""))
		}
	}
	return b.String()
}

type sendResult struct {
	MessageID string `json:"message_id"`
	Status    string `json:"status"`
	To        string `json:"to"`
	Online    bool   `json:"online"`
	Note      string `json:"note,omitempty"`
}

func (i *integration) sendMessage(ctx context.Context, call llm.ToolCall) (string, error) {
	var input struct {
		To      string `json:"to"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(call.Arguments), &input); err != nil {
		return "", fmt.Errorf("invalid SendMessage arguments: %w", err)
	}
	to := strings.TrimSpace(input.To)
	content := strings.TrimSpace(input.Content)
	if content == "" {
		return "", fmt.Errorf("content must not be empty")
	}
	if len(content) > maxContentBytes {
		return "", fmt.Errorf("content is larger than %d bytes", maxContentBytes)
	}
	if to == "" || to == i.cfg.Self {
		return "", fmt.Errorf("to must name another peer bot")
	}
	def, err := i.findPeer(to)
	if err != nil {
		return "", err
	}
	if !accepts(def.AcceptFrom, i.cfg.Label) {
		return "", fmt.Errorf("%s does not accept messages from %s", to, i.cfg.Label)
	}
	hop := 1
	if request, ok := sessiontools.AsyncRequestFromContext(ctx); ok && request.Source == eventing.AsyncRunPeer {
		i.mu.Lock()
		record, known := i.received[request.SourceID]
		i.mu.Unlock()
		if known {
			hop = record.Hop + 1
		}
	}
	if hop > i.cfg.MaxHops {
		return "", fmt.Errorf("message chain limit reached (%d hops); answer with what you have instead of messaging further", i.cfg.MaxHops)
	}

	id := NewMessageID()
	event := eventing.NewPeerMessageSent(i.gateway.ChannelID(), eventing.PeerMessageSentPayload{MessageID: id, To: to, Hop: hop})
	if err := i.gateway.PublishAsyncEvent(ctx, event); err != nil {
		return "", err
	}
	i.mu.Lock()
	i.apply(event)
	i.mu.Unlock()
	endpoint := BotEndpoint(to)
	if err := i.cfg.RunDir.Spool(Message{
		ID:           id,
		From:         i.endpoint,
		FromLabel:    i.cfg.Label,
		To:           endpoint,
		Content:      content,
		Hop:          hop,
		ExpectsReply: true,
	}); err != nil {
		return "", err
	}
	// The lock says whether the bot runs; the poke only hurries it along.
	poked := i.cfg.RunDir.Poke(endpoint)
	_, live := i.cfg.RunDir.Live(endpoint)
	result := sendResult{MessageID: id, Status: "queued", To: to, Online: live || poked}
	if !result.Online {
		result.Note = fmt.Sprintf("%s is not running; the message will be delivered when it starts", to)
	}
	data, _ := json.Marshal(result)
	return string(data), nil
}

func (i *integration) findPeer(name string) (subagents.Definition, error) {
	defs, err := i.cfg.Peers()
	if err != nil {
		return subagents.Definition{}, err
	}
	var names []string
	for _, def := range defs {
		if def.Name == name {
			return def, nil
		}
		if def.Name != i.cfg.Self {
			names = append(names, def.Name)
		}
	}
	if len(names) == 0 {
		return subagents.Definition{}, fmt.Errorf("unknown peer bot %q; no peer bots are configured", name)
	}
	return subagents.Definition{}, fmt.Errorf("unknown peer bot %q; available: %s", name, strings.Join(names, ", "))
}

func accepts(allowed []string, label string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, name := range allowed {
		if strings.EqualFold(strings.TrimSpace(name), label) {
			return true
		}
	}
	return false
}
