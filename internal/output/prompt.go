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

// PromptOutput is the quiet one-shot (-p) output: it writes each final
// assistant response to stdout as raw text and nothing else, so the result
// can be piped into other tools. Hook messages a user needs, such as why
// hooks ended the turn, go to stderr as [hooks] lines. Activity rendering is
// CLIOutput's job, used with -v.
type PromptOutput struct {
	w      io.Writer
	stderr io.Writer
}

func NewPromptOutput(stdout, stderr io.Writer) *PromptOutput {
	return &PromptOutput{w: stdout, stderr: stderr}
}

func (o *PromptOutput) RegisterHandlers(agentSession *agent.AgentSession) error {
	if err := agentSession.OnContextEvent(eventing.LLMAgentResponseCreated, o.HandleLLMAgentResponseCreated); err != nil {
		return err
	}
	return agentSession.OnAuditEvent(eventing.StatusUpdated, o.HandleStatusUpdated)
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
	_, err := fmt.Fprintln(o.w, content)
	return err
}

// HandleStatusUpdated shows user-facing hook messages and background flow progress.
func (o *PromptOutput) HandleStatusUpdated(e *types.Event) error {
	var payload eventing.Status
	if err := json.Unmarshal([]byte(e.Payload), &payload); err != nil {
		return err
	}
	if payload.Source != agent.HooksStatusSource && payload.Source != eventing.AsyncRunFlow {
		return nil
	}
	_, err := fmt.Fprintf(o.stderr, "[%s] %s\n", payload.Source, payload.Message)
	return err
}
