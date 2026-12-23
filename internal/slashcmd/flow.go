package slashcmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/research"
	"github.com/makkalot/caretz/lib/eventing"
)

type flowController struct {
	session  *agent.AgentSession
	registry *flow.Registry
}

func newFlowController(session *agent.AgentSession, extra []flow.Definition) (flowController, error) {
	registry := &flow.Registry{}
	def := research.Definition(researchWeb{session})
	def.CheckStart = func() error {
		for _, tool := range []string{"WebSearch", "WebFetch"} {
			if !session.BackgroundWebToolEnabled(tool) {
				return fmt.Errorf("/research requires %s to be enabled and configured", tool)
			}
		}
		return nil
	}
	for _, def := range append([]flow.Definition{def}, extra...) {
		if err := registry.Register(def); err != nil {
			return flowController{}, err
		}
	}
	return flowController{session, registry}, nil
}

func sessionFlowController(session *agent.AgentSession) (flowController, error) {
	if session == nil {
		return flowController{}, fmt.Errorf("agent session is required")
	}
	if integration, ok := session.Integration(flowIntegrationName); ok {
		if toolset, ok := integration.(flowIntegration); ok {
			return toolset.controller, nil
		}
	}
	return newFlowController(session, nil)
}

var errFlowNotFound = errors.New("no matching flow run")

func (c flowController) resolve(ref string) (string, error) {
	ids, err := c.session.BackgroundFlowRuns()
	if err != nil {
		return "", err
	}
	if ref == "" && len(ids) != 0 {
		return ids[len(ids)-1], nil
	}
	if slices.Contains(ids, ref) {
		return ref, nil
	}
	if len(ref) < 4 {
		return "", fmt.Errorf("%w %q in this session", errFlowNotFound, ref)
	}
	var matches []string
	for _, id := range ids {
		suffix, _ := strings.CutPrefix(id, c.session.ChannelID()+"-flow-")
		if strings.HasPrefix(id, ref) || strings.HasPrefix(suffix, ref) || c.session.BackgroundFlowShortID(id) == ref {
			matches = append(matches, id)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w %q in this session", errFlowNotFound, ref)
	case 1:
		return matches[0], nil
	default:
		return "", fmt.Errorf("ambiguous flow run %q: %s", ref, strings.Join(matches, ", "))
	}
}

func (c flowController) state(ref string) (flow.State, error) {
	id, err := c.resolve(ref)
	if err != nil {
		return flow.State{}, err
	}
	return c.session.InspectBackgroundFlow(id)
}

func (c flowController) start(ctx context.Context, name string, input any, yes bool) (string, error) {
	id, err := c.session.StartBackgroundFlow(ctx, c.registry, name, input, agent.FlowOptions{AutoApprove: yes})
	if err == nil {
		c.session.AnnounceSessionTools(flowToolNames...)
	}
	return queuedFlow(id, err)
}

func queuedFlow(id string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return "Flow run " + id + " queued.", nil
}

type flowAction struct {
	action, run, key string
	answer           *string
}

func (c flowController) apply(ctx context.Context, state flow.State, action flowAction, fromModel bool) (string, error) {
	switch action.action {
	case "answer", "resume":
		return queuedFlow(c.session.ContinueBackgroundFlow(ctx, c.registry, state, action.answer, ""))
	case "retry":
		if action.key == "" {
			return "", fmt.Errorf("retry requires a step key")
		}
		return queuedFlow(c.session.ContinueBackgroundFlow(ctx, c.registry, state, nil, action.key))
	case "restart":
		return queuedFlow(c.session.RestartBackgroundFlow(ctx, c.registry, state))
	case "cancel":
		if err := c.session.CancelBackgroundFlow(state.ID, fromModel); err != nil {
			return "", err
		}
		return "Cancelling flow " + state.ID + ".", nil
	default:
		return "", fmt.Errorf("unknown flow action %q", action.action)
	}
}

func (c flowController) status(ref string) (string, error) {
	if ref != "" {
		state, err := c.state(ref)
		if err != nil {
			return "", err
		}
		return formatFlowState(state), nil
	}
	ids, err := c.session.BackgroundFlowRuns()
	if err != nil {
		return "", err
	}
	if len(ids) == 0 {
		return "No flow runs in this session.", nil
	}
	var lines []string
	for i := len(ids) - 1; i >= 0; i-- {
		state, err := c.session.InspectBackgroundFlow(ids[i])
		if err != nil {
			lines = append(lines, fmt.Sprintf("%s · %v", ids[i], err))
			continue
		}
		state.ID = c.session.BackgroundFlowShortID(ids[i])
		lines = append(lines, state.Progress()+" · "+ids[i])
	}
	return strings.Join(lines, "\n"), nil
}

func formatFlowState(state flow.State) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s\nRun ID: %s\nTokens: %d", state.Name, state.Status, state.ID, state.TotalTokens)
	if state.Error != "" {
		fmt.Fprintf(&b, "\n%s", previewFlowValue(state.Error))
	}
	if pending := state.Pending; pending != nil && pending.Question != nil {
		fmt.Fprintf(&b, "\n\nPending question (%s)\n%s", pending.Key, pending.Question.Prompt)
		if len(pending.Question.Options) > 0 {
			fmt.Fprintf(&b, "\nOptions: %s", strings.Join(pending.Question.Options, ", "))
		}
		if pending.Question.Default != nil {
			fmt.Fprintf(&b, "\nDefault: %s", *pending.Question.Default)
		}
		fmt.Fprintf(&b, "\n/flow:answer %s TEXT", state.ID)
	}
	var keys []string
	for key := range state.Steps {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if len(keys) > 0 {
		b.WriteString("\n\nSteps")
		for _, key := range keys {
			fmt.Fprintf(&b, "\n- %s · %s", key, state.Steps[key].Status)
		}
	}
	return b.String()
}

func (c flowController) step(ctx context.Context, ref, key string) (string, error) {
	state, err := c.state(ref)
	if err != nil {
		return "", err
	}
	step, ok := state.Steps[key]
	if !ok {
		return "", fmt.Errorf("flow %s has no step %q", state.ID, key)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s\nRun ID: %s", key, step.Status, state.ID)
	for _, entry := range []struct {
		label string
		value *eventing.FlowValue
	}{{"Input", step.Input}, {"Output", step.Output}} {
		if entry.value == nil {
			continue
		}
		data, err := c.session.ReadBackgroundFlowValue(ctx, state.ID, entry.value)
		if err != nil {
			fmt.Fprintf(&b, "\n\n%s unavailable: %v", entry.label, err)
			continue
		}
		fmt.Fprintf(&b, "\n\n%s\n%s", entry.label, previewFlowValue(string(data)))
		if entry.value.Blob != nil {
			fmt.Fprintf(&b, "\nRun file: %s", entry.value.Blob.Name)
		}
	}
	if step.Error != "" {
		fmt.Fprintf(&b, "\n\nError\n%s", previewFlowValue(step.Error))
	}
	if step.ChildSessionID != "" {
		fmt.Fprintf(&b, "\nChild session: %s", step.ChildSessionID)
	}
	if step.Usage != nil {
		fmt.Fprintf(&b, "\nTokens: %d", step.Usage.TotalTokens)
	}
	return b.String(), nil
}

func previewFlowValue(s string) string {
	const limit = 8 * 1024
	if len(s) <= limit {
		return s
	}
	end := limit
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "\n[truncated]"
}
