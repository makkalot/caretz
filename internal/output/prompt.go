package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/types"
)

// PromptOutput keeps final responses on stdout and loop-guard notices on stderr.
type PromptOutput struct {
	stdout io.Writer
	stderr io.Writer
}

func NewPromptOutput(stdout, stderr io.Writer) *PromptOutput {
	return &PromptOutput{stdout: stdout, stderr: stderr}
}

func (o *PromptOutput) RegisterHandlers(agentSession *agent.AgentSession) error {
	if err := agentSession.OnContextEvent(eventing.LLMAgentResponseCreated, o.HandleLLMAgentResponseCreated); err != nil {
		return err
	}
	return agentSession.OnAuditEvent(eventing.StatusUpdated, o.handleStatusUpdated)
}

func (o *PromptOutput) handleStatusUpdated(e *types.Event) error {
	var payload eventing.Status
	if err := json.Unmarshal([]byte(e.Payload), &payload); err != nil {
		return err
	}
	if payload.Source != "loop-guard" {
		return nil
	}
	_, err := fmt.Fprintf(o.stderr, "[%s] %s\n", payload.Source, payload.Message)
	return err
}

func (o *PromptOutput) HandleLLMAgentResponseCreated(e *types.Event) error {
	var payload eventing.LLMAgentResponse
	if err := json.Unmarshal([]byte(e.Payload), &payload); err != nil {
		return err
	}
	content := strings.TrimRight(payload.Message.Content, "\n")
	if strings.TrimSpace(content) == "" {
		return nil
	}
	_, err := fmt.Fprintln(o.stdout, content)
	return err
}
