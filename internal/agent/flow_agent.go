package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
)

type flowAgentRunner struct {
	session  *AgentSession
	readOnly bool
}

func (r flowAgentRunner) RunAgent(ctx context.Context, req flow.AgentRequest) (flow.AgentResult, error) {
	var result flow.AgentResult
	child, err := r.session.NewChildSessionWithOptions(ChildSessionOptions{
		Prefix: "step", SystemPrompt: cmp.Or(req.Role.Prompt, "Complete the requested structured task."),
		ToolRegistry:      flowRoleTools(r.session, req.Role.AllowedTools, r.readOnly),
		IsolatedExecution: true, NonInteractivePermissions: true,
	})
	if err != nil {
		return result, fmt.Errorf("open flow step %q: %w", req.Key, err)
	}
	result.ChildSessionID = child.ChannelID()
	defer func() {
		if closeErr := child.Close(); closeErr != nil {
			child.logger.Warn("Close flow step %s: %v", child.channelId, closeErr)
		}
	}()
	// Link the child before the model call so listings can hide it even
	// while the step is running or after a crash before its terminal event.
	owner := r.session.ChannelID()
	if err := r.session.AppendAuditEvent(eventing.NewSubagentInvocationStarted(owner, req.Key, result.ChildSessionID, owner, "", child.ContextWindow())); err != nil {
		return result, fmt.Errorf("record flow step %q child session: %w", req.Key, err)
	}
	if ref := strings.TrimSpace(req.Role.Model); ref != "" {
		model, err := child.resolveSubagentModel(ctx, SubagentModelRequest{Name: req.Key, Ref: ref})
		if err != nil {
			return result, err
		}
		if err := child.SwitchModel(model.Provider, model.ContextWindow, model.ReservedTokens, model.KeepRecentTokens, model.SummaryTokens); err != nil {
			return result, err
		}
	}
	var usage llm.Usage
	ctx = context.WithValue(ctx, flowUsageKey{}, &usage)
	target := req.NewOutput()
	_, err = child.runStructured(child.withAutoDeniedPermissions(ctx), "Step input (JSON):\n"+string(req.Input), target, req.ValidateOutput, decodeStructuredObject)
	result.Usage = usage
	if err == nil {
		result.Output, err = json.Marshal(target)
	}
	return result, err
}

type flowUsageKey struct{}

// Each structured step owns its counter, including retries and tool turns.
func recordFlowUsage(ctx context.Context, usage llm.Usage) {
	if total, ok := ctx.Value(flowUsageKey{}).(*llm.Usage); ok {
		total.PromptTokens += usage.PromptTokens
		total.CachedPromptTokens += usage.CachedPromptTokens
		total.CompletionTokens += usage.CompletionTokens
		total.ReasoningTokens += usage.ReasoningTokens
		total.TotalTokens += usage.TotalTokens
	}
}
