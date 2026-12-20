package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	ctxstore "github.com/makkalot/caretz/internal/context"
	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/tasks"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

type AgentTurn struct {
	OriginatorID            string
	ParentOriginatorID      string
	ParentOriginatorVersion uint64
	Message                 llm.Message
	Summary                 bool
	Stop                    <-chan struct{}
}

// AgentLoop owns the executable agent loop state: model runtime, tools, active
// LLM messages, compaction policy, and task state. AgentSession owns identity,
// durable event logs, and session lifecycle around this loop.
type AgentLoop struct {
	systemPrompt       string
	llmMessagesMu      sync.RWMutex
	llmMessages        []llm.Message
	llmToolDefinitions []llm.ToolDefinition
	llmProviderMu      sync.RWMutex
	llmProvider        llm.Provider
	// loggedModel is the model+endpoint last named in the log, so -v shows a
	// switch once instead of repeating the model on every turn.
	loggedModel           string
	toolRegistryMu        sync.RWMutex
	toolRegistry          *tools.Registry
	ownsSessionExecution  bool
	logger                *log.Logger
	contextManager        ctxstore.Manager
	contextSessionStore   *ctxstore.ContextSessionStore
	assistantDeltaMu      sync.RWMutex
	assistantDeltaHandler func(delta string, clear bool)

	taskState                  *tasks.State
	taskMutationsSinceSnapshot int
	disableTasks               bool

	loopGuardMu sync.RWMutex
	loopGuard   *loopGuardHooks

	// hooks holds user hooks and permission rules; nil when none are set.
	hooksMu sync.RWMutex
	hooks   *sessionHooks

	// dates stamps new messages with the current date; nil when the date is
	// turned off.
	dates              *dateStamper
	disableCurrentDate bool

	// toolsNotice lists the deferred session tools the model should be told
	// about; see AnnounceSessionTools.
	toolsNoticeMu sync.Mutex
	toolsNotice   []string
}

type AgentLoopParams struct {
	Logger                     *log.Logger
	Provider                   llm.Provider
	ToolRegistry               *tools.Registry
	SystemPrompt               string
	ContextManager             ctxstore.Manager
	ContextSessionStore        *ctxstore.ContextSessionStore
	Messages                   []llm.Message
	ToolDefinitions            []llm.ToolDefinition
	TaskState                  *tasks.State
	TaskMutationsSinceSnapshot int
	DisableTasks               bool
	// DisableCurrentDate stops stamping messages with the current date.
	DisableCurrentDate bool
	// Now is the clock for date stamps; nil uses time.Now.
	Now func() time.Time
}

func NewAgentLoop(params AgentLoopParams) *AgentLoop {
	var dates *dateStamper
	if !params.DisableCurrentDate {
		dates = newDateStamper(params.Now)
	}
	loop := &AgentLoop{
		dates:                      dates,
		disableCurrentDate:         params.DisableCurrentDate,
		systemPrompt:               params.SystemPrompt,
		llmMessages:                cloneMessages(params.Messages),
		llmToolDefinitions:         append([]llm.ToolDefinition(nil), params.ToolDefinitions...),
		llmProvider:                params.Provider,
		toolRegistry:               params.ToolRegistry,
		logger:                     params.Logger,
		contextManager:             params.ContextManager,
		contextSessionStore:        params.ContextSessionStore,
		taskState:                  params.TaskState,
		taskMutationsSinceSnapshot: params.TaskMutationsSinceSnapshot,
		disableTasks:               params.DisableTasks,
	}
	setReasoningReplay(params.ContextManager, loop.currentProvider)
	return loop
}

func setReasoningReplay(manager ctxstore.Manager, provider func() llm.Provider) {
	if manager, ok := manager.(interface {
		SetReasoningReplay(func([]llm.Message) []llm.Message)
	}); ok {
		manager.SetReasoningReplay(func(messages []llm.Message) []llm.Message {
			return llm.ReplayMessages(provider(), messages)
		})
	}
}

func (l *AgentLoop) Run(ctx context.Context, turn AgentTurn) (*llm.Response, error) {
	if l == nil {
		return nil, fmt.Errorf("agent loop is required")
	}
	return l.run(ctx, turn)
}

func (l *AgentLoop) IsEventProcessed(e *types.Event) (bool, error) {
	if l == nil || l.contextSessionStore == nil {
		return false, fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.IsEventProcessed(e)
}

func (l *AgentLoop) IsUserEventInContext(e *types.Event) (bool, error) {
	if l == nil || l.contextSessionStore == nil {
		return false, fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.IsUserEventInContext(e)
}

// StoredUserMessage returns the stored copy of the user message from the log
// event at parentVersion; see ctxstore.ContextSessionStore.StoredUserMessage.
func (l *AgentLoop) StoredUserMessage(parentVersion uint64, normalize func(string) string, contents ...string) (string, bool, error) {
	if l == nil || l.contextSessionStore == nil {
		return "", false, fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.StoredUserMessage(parentVersion, normalize, contents...)
}

func (l *AgentLoop) AppendUserMessage(e *types.Event) error {
	if l == nil || l.contextSessionStore == nil {
		return fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.AppendUserMessage(e)
}

func (l *AgentLoop) OnContextEvent(eventType string, handler eventing.HandleFunc) error {
	if l == nil || l.contextSessionStore == nil {
		return fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.AddEventHandler(eventType, handler)
}

func (l *AgentLoop) ContextEvents(channelID string) ([]*types.Event, error) {
	if l == nil || l.contextSessionStore == nil {
		return nil, fmt.Errorf("agent loop context store is required")
	}
	return l.contextSessionStore.GetAllContextEvents(channelID)
}
