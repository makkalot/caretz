package slashcmd

import (
	"context"
	"fmt"

	"github.com/makkalot/caretz/internal/agent"
)

// memoryIntegration names the session integration that holds memory; see
// internal/memory.IntegrationName.
const memoryIntegration = "memory"

// memoryReporter is the part of the memory integration /memory needs.
type memoryReporter interface {
	Report(ctx context.Context) (string, error)
}

// MemoryCommand shows the session's memory as it is now.
type MemoryCommand struct{}

func (MemoryCommand) Name() string        { return "memory" }
func (MemoryCommand) Description() string { return "Show what caretz remembers" }
func (MemoryCommand) Usage() string       { return "/memory" }
func (MemoryCommand) Aliases() []string   { return nil }

func (MemoryCommand) Run(ctx context.Context, session *agent.AgentSession, args string) (Result, error) {
	if err := rejectArguments("memory", args); err != nil {
		return Result{}, err
	}
	if session == nil {
		return Result{}, fmt.Errorf("agent session is required")
	}
	integration, ok := session.Integration(memoryIntegration)
	reporter, isReporter := integration.(memoryReporter)
	if !ok || !isReporter {
		return Result{Message: "Memory is off in this session. Start caretz with --memory, or set memory.enabled in your config. Incognito sessions never write memory."}, nil
	}
	report, err := reporter.Report(ctx)
	if err != nil {
		return Result{}, fmt.Errorf("read memory: %w", err)
	}
	return Result{Message: report}, nil
}
