package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/internal/uuid"
	"github.com/makkalot/caretz/lib/llm"
)

type backgroundWebKey struct{}

type backgroundWebSession struct {
	owner, run *AgentSession
	stop       context.CancelCauseFunc
}

// BackgroundWebToolEnabled checks the policy that a new run will inherit.
func (a *AgentSession) BackgroundWebToolEnabled(name string) bool {
	return a.backgroundToolRegistry().IsToolEnabled(name)
}

func (a *AgentSession) backgroundToolRegistry() *tools.Registry {
	parent := a.ToolRegistry()
	registry := parent.ForSubagent().WithoutBackgroundJobs().WithLivePermissionsFrom(parent)
	if parent.WorkspaceReadOnly() {
		registry = registry.WithReadOnlyWorkspace()
	}
	return registry
}

func (a *AgentSession) backgroundWeb(ctx context.Context) (backgroundWebSession, error) {
	run, ok := ctx.Value(backgroundWebKey{}).(backgroundWebSession)
	if !ok || run.owner != a {
		return backgroundWebSession{}, fmt.Errorf("background web access requires an owned flow run")
	}
	return run, nil
}

func (a *AgentSession) WithBackgroundWebSearchBudget(ctx context.Context, used int) (context.Context, error) {
	run, err := a.backgroundWeb(ctx)
	if err != nil {
		return nil, err
	}
	return run.run.ToolRegistry().WithWebSearchBudget(ctx, used)
}

func (a *AgentSession) SearchBackgroundWeb(ctx context.Context, args tools.WebSearchToolArguments) (tools.WebSearchResponse, error) {
	var response tools.WebSearchResponse
	output, err := backgroundWebCall(a, ctx, "WebSearch", &args, func(ctx context.Context, registry *tools.Registry) (string, error) {
		var err error
		response, err = registry.SearchWeb(ctx, args)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(response)
		return string(data), err
	})
	if err != nil {
		return tools.WebSearchResponse{}, err
	}
	var filtered tools.WebSearchResponse
	if err := json.Unmarshal([]byte(output), &filtered); err != nil {
		return tools.WebSearchResponse{}, fmt.Errorf("decode web search hook output: %w", err)
	}
	// A post hook can redact or reorder search results. Only the provider's
	// URLs can become fetch targets.
	original := make(map[string]bool, len(response.Results))
	for _, result := range response.Results {
		original[result.URL] = true
	}
	results := filtered.Results[:0]
	for _, result := range filtered.Results {
		if original[result.URL] {
			results = append(results, result)
		}
	}
	filtered.Results = results
	return filtered, nil
}

// FetchBackgroundWeb returns the effective URL after a pre hook rewrites it.
func (a *AgentSession) FetchBackgroundWeb(ctx context.Context, args tools.WebFetchToolArguments) (address, content string, err error) {
	content, err = backgroundWebCall(a, ctx, "WebFetch", &args, func(ctx context.Context, registry *tools.Registry) (string, error) {
		return registry.FetchWeb(ctx, args)
	})
	return strings.TrimSpace(args.URL), content, err
}

func backgroundWebCall[Args any](a *AgentSession, ctx context.Context, name string, args *Args, call func(context.Context, *tools.Registry) (string, error)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	background, err := a.backgroundWeb(ctx)
	if err != nil {
		return "", err
	}
	child := background.run
	registry := child.ToolRegistry()
	if !registry.IsToolEnabled(name) {
		return "", fmt.Errorf("%s tool is disabled or not configured", name)
	}
	data, err := json.Marshal(args)
	if err != nil {
		return "", fmt.Errorf("encode %s arguments: %w", name, err)
	}
	// The orchestration child never runs model turns or switches runtime.
	// The parent's mutable tool definitions are never read here.
	ctx = tools.WithPermissionRequester(ctx, nil)
	tc := llm.ToolCall{ID: uuid.NewV4().String(), Name: name, Arguments: string(data)}
	start := time.Now()
	tc, _, err = child.preToolUse(ctx, tc)
	var stopped *HookStopError
	if errors.As(err, &stopped) {
		background.stop(fmt.Errorf("%w: %w", flow.ErrInterrupted, err))
		return "", err
	}
	var content string
	if err == nil {
		var updated Args
		if err = json.Unmarshal([]byte(tc.Arguments), &updated); err == nil {
			*args = updated
			content, err = call(ctx, registry)
		}
	}
	if err != nil {
		content = err.Error()
	}
	content, hookErr := child.postToolUse(ctx, tc, content, err != nil, time.Since(start))
	if errors.As(hookErr, &stopped) {
		background.stop(fmt.Errorf("%w: %w", flow.ErrInterrupted, hookErr))
	}
	return StripHookContext(content), errors.Join(err, hookErr)
}
