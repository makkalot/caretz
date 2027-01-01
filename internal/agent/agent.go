package agent

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	ctxstore "github.com/makkalot/caretz/internal/context"
	"github.com/makkalot/caretz/internal/log"
	"github.com/makkalot/caretz/internal/sessiontools"
	"github.com/makkalot/caretz/internal/subagents"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/internal/turnscope"
	"github.com/makkalot/caretz/internal/uuid"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/eventstore"
	"github.com/makkalot/caretz/lib/llm"
	libruntime "github.com/makkalot/caretz/lib/runtime"
	"github.com/makkalot/caretz/lib/types"
)

type AgentSession struct {
	*AgentLoop

	adapterType           string
	channelId             string
	baseDir               string
	workspaceDir          string
	agentsDirs            []string
	agentsMu              sync.Mutex
	agentPaths            map[string]string
	allowedAgents         map[string]bool
	inMemorySessionStore  bool
	disableContextManager bool
	// subagentSystemPrompt is the prompt of child sessions whose agent
	// file has none. Empty means the session's own prompt.
	subagentSystemPrompt string

	eventSessionStore       *ctxstore.EventSessionStore
	subagentModelResolver   SubagentModelResolver
	executionMu             executionLock
	idle                    idleCompactionState
	lifecycleCtx            context.Context
	lifecycleCancel         context.CancelFunc
	asyncRequests           eventing.Subscription
	asyncWG                 sync.WaitGroup
	asyncStartOnce          sync.Once
	asyncStartErr           error
	asyncOwnedMu            sync.Mutex
	asyncOwned              map[string]*ownedAsyncRun
	childSession            bool
	subagentToolsInstalled  bool
	asyncPrepared           map[string]*asyncChild // by request ID; guarded by asyncOwnedMu
	backgroundRuns          map[string]*asyncChild // by child session ID; guarded by asyncOwnedMu
	backgroundWG            sync.WaitGroup         // one count per entry in backgroundRuns
	asyncUnreachable        sync.Map               // run models already announced unreachable
	reportMu                sync.Mutex
	pendingReports          []*subagentReport
	reportDraining          bool
	reportsIdle             chan struct{} // closed once queued reports are delivered; nil when none are
	activeChildrenMu        sync.Mutex
	activeChildren          map[string]struct{} // open child sessions, by channel ID
	onClose                 func()
	asyncTurnRunner         atomic.Pointer[asyncTurnFrontend]
	integrationMu           sync.Mutex
	integrations            map[string]sessiontools.Integration
	integrationFactories    []sessiontools.Factory
	closeOnce               sync.Once
	permissionMu            sync.Mutex
	pendingPermissions      map[string]*pendingPermission
	permissionResolutions   map[string]eventing.PermissionResolution
	sessionPermissionGrants []sessionPermissionGrant
	permissionTimeout       time.Duration
	// nonInteractivePermissions denies approval requests as soon as they are
	// recorded, for children that run with no one to answer, such as
	// background subagents.
	nonInteractivePermissions bool
}

type SubagentModelResolution struct {
	Ref              string
	Model            string
	Provider         llm.Provider
	ContextWindow    int
	ReservedTokens   int
	KeepRecentTokens int
	SummaryTokens    int
	// BaseURL and APIKey let tools that call the model directly, such as
	// LocalImage, reach the same endpoint as Provider.
	BaseURL string
	APIKey  string
}

type SubagentModelRequest struct {
	Name            string
	WorkspaceDir    string
	Ref             string
	ReasoningEffort string
	// ValidateOnly resolves the model without starting a child, so a
	// fallback is reported when the child starts, not during validation.
	ValidateOnly bool
}

type SubagentModelResolver interface {
	ResolveSubagentModel(ctx context.Context, request SubagentModelRequest) (SubagentModelResolution, error)
}

var ErrGracefulStop = libruntime.ErrGracefulStop

const (
	maxConsecutiveEmptyLLMResponses = 3
	maxContextSizeRecoveries        = 1
	contextSizeRetryHeadroomTokens  = 1024
	callSubagentToolName            = "CallSubagent"
)

type ChildSessionOptions struct {
	Prefix       string
	SystemPrompt string
	ToolRegistry *tools.Registry
	// IsolatedExecution gives the child its own session shell instead of the
	// parent's, so a stricter sandbox policy on ToolRegistry applies to Bash.
	IsolatedExecution bool
	// ResumeChannelID reopens that child session instead of creating one. Any
	// turn its process did not finish is ended first, so it restores cleanly.
	ResumeChannelID string
	// NonInteractivePermissions denies the child's approval requests at once
	// instead of waiting for an answer no one will give.
	NonInteractivePermissions bool
}

type SessionParams struct {
	BaseDir               string
	WorkspaceDir          string
	Logger                *log.Logger
	Provider              llm.Provider
	ToolRegistry          *tools.Registry
	SystemPrompt          string
	ContextManager        ctxstore.Manager
	DisableContextManager bool
	ContextWindow         int
	ReservedTokens        int
	KeepRecentTokens      int
	SummaryTokens         int
	InMemorySessionStore  bool
	DisableTasks          bool
	// PermissionTimeout denies an unanswered permission request after this
	// long. Zero waits until the user answers or the turn is cancelled.
	PermissionTimeout time.Duration
	// ChildSession marks a session run by another session. It gets no tools for
	// managing subagents, because it cannot start any.
	ChildSession bool
	// DisableCurrentDate stops stamping messages with the current date, for
	// reproducible runs.
	DisableCurrentDate bool
	// Now is the clock for date stamps; nil uses time.Now. Tests set it.
	Now func() time.Time
	// SubagentSystemPrompt replaces SystemPrompt for child sessions whose
	// agent file has no prompt, when a profile's main block gives the
	// session a prompt of its own.
	SubagentSystemPrompt string
}

func NewAgentSession(adapterType, channelId string, params SessionParams) (*AgentSession, error) {
	params, err := normalizeSessionParams(params)
	if err != nil {
		return nil, err
	}
	return newAgentSessionWithContextManager(adapterType, channelId, params)
}

func normalizeSessionParams(params SessionParams) (SessionParams, error) {
	if strings.TrimSpace(params.BaseDir) == "" && !params.InMemorySessionStore {
		return SessionParams{}, fmt.Errorf("base dir is required")
	}
	if params.Provider == nil {
		return SessionParams{}, fmt.Errorf("llm provider is required")
	}
	if params.ContextManager != nil && params.DisableContextManager {
		return SessionParams{}, fmt.Errorf("context manager and DisableContextManager cannot both be set")
	}
	if strings.TrimSpace(params.WorkspaceDir) == "" {
		if params.InMemorySessionStore {
			workspaceDir, err := os.Getwd()
			if err != nil {
				return SessionParams{}, fmt.Errorf("failed to get current working directory: %w", err)
			}
			params.WorkspaceDir = workspaceDir
		} else {
			params.WorkspaceDir = filepath.Dir(filepath.Dir(params.BaseDir))
		}
	}
	if params.Logger == nil {
		params.Logger = log.New()
	}
	if params.PermissionTimeout < 0 {
		params.PermissionTimeout = 0
	}
	if params.ToolRegistry == nil {
		params.ToolRegistry = &tools.Registry{Logger: params.Logger}
	}
	if params.ContextWindow <= 0 {
		params.ContextWindow = 200000
	}
	if params.ReservedTokens <= 0 {
		params.ReservedTokens = maxInt(8192, int(float64(params.ContextWindow)*0.08))
	}
	if params.KeepRecentTokens <= 0 {
		params.KeepRecentTokens = maxInt(8192, int(float64(params.ContextWindow)*0.15))
	}
	if params.SummaryTokens <= 0 {
		params.SummaryTokens = defaultSessionSummaryTokens(params.KeepRecentTokens)
	}
	return params, nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func defaultSessionSummaryTokens(keepRecentTokens int) int {
	target := keepRecentTokens / 2
	if target < 2000 {
		return 2000
	}
	if target > 6000 {
		return 6000
	}
	return target
}

func newAgentSessionWithContextManager(adapterType, channelId string, params SessionParams) (*AgentSession, error) {
	baseDir := params.BaseDir
	workspaceDir := params.WorkspaceDir
	logger := params.Logger
	llmProvider := params.Provider
	toolRegistry := params.ToolRegistry
	toolRegistry, ownsSessionExecution := toolRegistry.BindSessionExecution()
	contextWindow := params.ContextWindow
	reservedTokens := params.ReservedTokens
	keepRecentTokens := params.KeepRecentTokens
	summaryTokens := params.SummaryTokens
	systemPrompt := params.SystemPrompt

	disableTasks := params.DisableTasks
	if !disableTasks && toolRegistry != nil && (!toolRegistry.IsToolEnabled(updateTasksToolName) || !toolRegistry.IsToolEnabled(listTasksToolName)) {
		disableTasks = true
	}

	if !disableTasks {
		systemPrompt = systemPromptWithTaskGuidance(systemPrompt)
	}
	if !params.DisableCurrentDate {
		systemPrompt = systemPromptWithDateGuidance(systemPrompt)
	}
	var eventsLog eventstore.Store
	var contextStore eventstore.Store
	if params.InMemorySessionStore {
		eventsLog = eventstore.NewInMemoryStore()
		contextStore = eventstore.NewInMemoryStore()
	} else {
		finalPath := filepath.Join(baseDir, adapterType, channelId)
		if _, err := os.Stat(finalPath); os.IsNotExist(err) {
			if err := os.MkdirAll(finalPath, 0755); err != nil {
				return nil, err
			}
		}

		eventsPath := filepath.Join(finalPath, "events.jsonpl")
		fileEventsLog, err := eventstore.NewFileMemoryStore(eventsPath)
		if err != nil {
			return nil, fmt.Errorf("failed to create events log store: %w", err)
		}
		eventsLog = fileEventsLog

		contextStorePath := filepath.Join(finalPath, "context.jsonpl")
		fileContextStore, err := eventstore.NewFileMemoryStore(contextStorePath)
		if err != nil {
			return nil, fmt.Errorf("failed to create context store: %w", err)
		}
		contextStore = fileContextStore
	}

	if eventsLog == nil {
		return nil, fmt.Errorf("failed to create events log store")
	}
	if contextStore == nil {
		return nil, fmt.Errorf("failed to create context store")
	}

	eventSessionStore, err := ctxstore.NewEventSessionStore(adapterType, channelId, baseDir, eventsLog)
	if err != nil {
		return nil, fmt.Errorf("failed to create event session store: %w", err)
	}

	eventLoop := eventing.NewSyncEventLoop(context.Background())

	contextSessionStore, err := ctxstore.NewContextSessionStore(channelId, eventSessionStore, contextStore, eventLoop)
	if err != nil {
		return nil, fmt.Errorf("failed to create context session store: %w", err)
	}

	llmToolDefinitions := toolRegistry.ToolDefinitions()

	contextManager := params.ContextManager
	if contextManager == nil {
		if params.DisableContextManager {
			contextManager = ctxstore.NewDisabledManager(contextSessionStore, contextWindow, reservedTokens, keepRecentTokens, systemPrompt, summaryTokens)
		} else {
			contextManager = ctxstore.NewCompactionManager(contextSessionStore, contextWindow, reservedTokens, keepRecentTokens, systemPrompt, summaryTokens)
		}
	}
	if debugManager, ok := contextManager.(interface {
		SetDebugLogger(func(format string, args ...interface{}))
	}); ok {
		debugManager.SetDebugLogger(logger.Debug)
	}

	// Restore llmMessages using the context manager so implementations can
	// decide whether summaries, trimming, or raw history should be replayed.
	logger.Debug("Restoring context: adapter=%s session=%s context_window=%d reserved_tokens=%d keep_recent_tokens=%d summary_tokens=%d", adapterType, channelId, contextWindow, reservedTokens, keepRecentTokens, contextManager.SummaryTokens())
	llmMessages, err := contextManager.RestoreContext(channelId)
	if err != nil {
		return nil, fmt.Errorf("failed to restore context: %w", err)
	}
	taskState, mutationsSinceSnapshot, err := contextSessionStore.RestoreTaskState(channelId)
	if err != nil {
		return nil, fmt.Errorf("failed to restore task state: %w", err)
	}
	loop := NewAgentLoop(AgentLoopParams{
		Logger:                     logger,
		Provider:                   llmProvider,
		ToolRegistry:               toolRegistry,
		SystemPrompt:               systemPrompt,
		ContextManager:             contextManager,
		ContextSessionStore:        contextSessionStore,
		Messages:                   llmMessages,
		ToolDefinitions:            llmToolDefinitions,
		TaskState:                  taskState,
		TaskMutationsSinceSnapshot: mutationsSinceSnapshot,
		DisableTasks:               disableTasks,
		DisableCurrentDate:         params.DisableCurrentDate,
		Now:                        params.Now,
	})
	loop.ownsSessionExecution = ownsSessionExecution
	if len(llmMessages) > 0 {
		logger.Info("context restored %d messages, ~%d tokens", len(llmMessages), contextManager.EstimateRawTokens(llmMessages, llmToolDefinitions))
	}

	session := &AgentSession{
		AgentLoop: loop,

		adapterType:           adapterType,
		channelId:             channelId,
		baseDir:               baseDir,
		workspaceDir:          workspaceDir,
		agentPaths:            subagents.Snapshot([]string{subagents.AgentsDir(workspaceDir)}),
		inMemorySessionStore:  params.InMemorySessionStore,
		disableContextManager: params.DisableContextManager,
		subagentSystemPrompt:  params.SubagentSystemPrompt,

		eventSessionStore:     eventSessionStore,
		integrations:          map[string]sessiontools.Integration{},
		pendingPermissions:    map[string]*pendingPermission{},
		permissionResolutions: map[string]eventing.PermissionResolution{},
		permissionTimeout:     params.PermissionTimeout,
	}
	session.lifecycleCtx, session.lifecycleCancel = context.WithCancel(context.Background())
	if err := session.restorePermissionResolutions(); err != nil {
		return nil, err
	}
	sessionToolRegistry, err := toolRegistry.WithSessionTool(callSubagentTool(session.handleCallSubagentToolCall))
	if err != nil {
		return nil, err
	}
	if err := loop.SwitchRuntime(sessionToolRegistry, loop.systemPrompt); err != nil {
		return nil, err
	}
	session.childSession = params.ChildSession
	session.installSubagentControlTools()
	return session, nil
}

func (a *AgentSession) Call(ctx context.Context, prompt string) (*llm.Response, error) {
	return a.CallUntilStop(ctx, prompt, nil)
}

// CallUserEvent accepts a new adapter user event only after acquiring the
// session. accepted runs after the audit append, before model execution.
func (a *AgentSession) CallUserEvent(ctx context.Context, e *types.Event, accepted func()) (*llm.Response, error) {
	defer a.enterIdleActivity()()
	if err := a.executionMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer a.executionMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if e == nil || e.EventType != eventing.LogMessageUserCreated {
		return nil, fmt.Errorf("expected %s event", eventing.LogMessageUserCreated)
	}
	if err := a.AppendAuditEvent(e); err != nil {
		return nil, err
	}
	if accepted != nil {
		accepted()
	}
	return a.processUserEventUntilStop(ctx, e, nil)
}

func (a *AgentSession) CallUntilStop(ctx context.Context, prompt string, stop <-chan struct{}) (*llm.Response, error) {
	defer a.enterIdleActivity()()
	if err := a.executionMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer a.executionMu.Unlock()
	return a.callUntilStopUnlocked(ctx, prompt, stop)
}

// CallUntilStopWithPermissions runs one foreground turn that may pause for a
// decision through PendingPermissions and ResolvePermission.
func (a *AgentSession) CallUntilStopWithPermissions(ctx context.Context, prompt string, stop <-chan struct{}) (*llm.Response, error) {
	defer a.enterIdleActivity()()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = tools.WithPermissionRequester(ctx, a.requestPermission)
	ctx = tools.WithSessionPermissions(ctx, a.hasSessionPermissionGrant)
	ctx = tools.WithQuestionAsker(ctx, a.askQuestions)
	if err := a.executionMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer a.executionMu.Unlock()
	return a.callUntilStopUnlocked(ctx, prompt, stop)
}

func (a *AgentSession) callUntilStopUnlocked(ctx context.Context, prompt string, stop <-chan struct{}) (*llm.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e := eventing.NewLogMessage(a.channelId, prompt)
	// A background run records where its message came from, so clients can
	// show it as that source's message rather than the user's.
	if request, ok := sessiontools.AsyncRequestFromContext(ctx); ok && request.Source != "" {
		e = eventing.NewLogMessageWithOrigin(a.channelId, prompt, request.Display, &eventing.MessageOrigin{
			Source:   request.Source,
			SourceID: request.SourceID,
			Fields:   request.OriginFields,
		})
	}

	if err := a.eventSessionStore.Append(e); err != nil {
		return nil, fmt.Errorf("failed to append event to event session store: %w", err)
	}
	return a.processUserEventUntilStop(ctx, e, stop)
}

// ProcessUserEvent runs the agent for an already durable generic user event.
// Adapters use this entry point so retries never append a second user message.
func (a *AgentSession) ProcessUserEvent(ctx context.Context, e *types.Event) (*llm.Response, error) {
	return a.ProcessUserEventUntilStop(ctx, e, nil)
}

func (a *AgentSession) ProcessUserEventUntilStop(ctx context.Context, e *types.Event, stop <-chan struct{}) (*llm.Response, error) {
	defer a.enterIdleActivity()()
	if err := a.executionMu.LockContext(ctx); err != nil {
		return nil, err
	}
	defer a.executionMu.Unlock()
	return a.processUserEventUntilStop(ctx, e, stop)
}

func (a *AgentSession) processUserEventUntilStop(ctx context.Context, e *types.Event, stop <-chan struct{}) (response *llm.Response, returnErr error) {
	if err := a.reconcileIdleContext(); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx = llm.WithSessionID(ctx, a.llmSessionID())
	ctx = llm.WithTurnState(ctx)
	if e == nil || e.EventType != eventing.LogMessageUserCreated {
		return nil, fmt.Errorf("expected %s event", eventing.LogMessageUserCreated)
	}
	existing, err := a.eventSessionStore.GetLatestAgentResponseForUserMessage(e)
	if err != nil {
		return nil, fmt.Errorf("failed to check existing response: %w", err)
	}
	retryingInterruptedTurn := existing != nil && existing.EventType == eventing.LogMessageAgentInterrupted
	if existing != nil && !retryingInterruptedTurn {
		return nil, nil
	}
	userMessage, err := eventing.DecodeLogMessage(e)
	if err != nil {
		return nil, fmt.Errorf("failed to decode user message: %w", err)
	}
	turnID := uuid.NewV4().String()
	if err := a.AppendAuditEvent(eventing.NewAgentTurnStarted(a.channelId, turnID, userMessage.MessageID)); err != nil {
		return nil, fmt.Errorf("failed to append agent turn started event: %w", err)
	}
	defer func() {
		recovered := recover()
		status := agentTurnStatus(returnErr, ctx)
		errText := ""
		if returnErr != nil {
			errText = returnErr.Error()
		}
		if recovered != nil {
			status = eventing.AgentTurnPanicked
			errText = fmt.Sprint(recovered)
		}
		if err := a.AppendAuditEvent(eventing.NewAgentTurnCompleted(a.channelId, turnID, userMessage.MessageID, status, errText)); err != nil {
			if returnErr == nil && recovered == nil {
				returnErr = fmt.Errorf("failed to append agent turn completed event: %w", err)
			} else {
				a.logger.Warn("Failed to append agent turn completed event: %v", err)
			}
		}
		if recovered != nil {
			panic(recovered)
		}
	}()
	newEvent, converted, err := a.convertToContextEvent(ctx, e)
	var blocked *PromptBlockedError
	if errors.As(err, &blocked) {
		return nil, blocked
	}
	var stopped *HookStopError
	if errors.As(err, &stopped) {
		return nil, stopped
	}
	if err != nil {
		return nil, fmt.Errorf("failed to convert event to context event: %w", err)
	}

	if !converted {
		a.logger.Debug("event is not a user message, skipping context conversion: %v", e)
		return nil, nil
	}

	processed, err := a.IsEventProcessed(newEvent)
	if err != nil {
		return nil, fmt.Errorf("failed to check if event is processed: %w", err)
	}
	inContext, err := a.IsUserEventInContext(newEvent)
	if err != nil {
		return nil, fmt.Errorf("failed to check if event is in context: %w", err)
	}

	// we need to call the llm with the new message
	newLLMmessage, err := a.convertEventToLLMMessage(newEvent)
	if err != nil {
		return nil, fmt.Errorf("failed to convert event to llm message: %w", err)
	}
	parentScope := turnscope.From(ctx)
	scope := &turnscope.Scope{}
	if parentScope != nil {
		parentScope.Register(func() (string, error) { notes, err := scope.Stop(); return strings.Join(notes, "\n"), err })
	}
	ctx = turnscope.With(ctx, scope)
	// A subagent running inside its parent's turn keeps the parent's
	// notifier: the parent outlives the child and owns the shared shell.
	// A child run outside one, such as a goal worker, gets none: its task is
	// over when its turn ends, so a report turn after it is read by no one
	// and races the caller collecting the child's result.
	if !tools.HasBackgroundJobNotifier(ctx) && !a.childSession {
		ctx = tools.WithBackgroundJobNotifier(ctx, a.reportBackgroundJob)
	}
	userPersisted := inContext && !retryingInterruptedTurn
	defer func() {
		if returnErr == nil {
			return
		}
		if ctx.Err() != nil {
			notes, cleanupErr := scope.Stop()
			returnErr = errors.Join(returnErr, cleanupErr)
			if !userPersisted {
				if err := a.AppendUserMessage(newEvent); err != nil {
					returnErr = errors.Join(returnErr, err)
					return
				}
				a.appendActiveMessage(*newLLMmessage)
			}
			if err := a.finalizeInterruptedTurnWithNotes(newEvent.Originator.ID, e.Originator.ID, e.Originator.Version, userMessage.MessageID, classifyRecoveryReason(returnErr), notes); err != nil {
				returnErr = errors.Join(returnErr, err)
			}
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	preflightCompacted := false
	if a.contextManager != nil {
		pendingMessages := append(a.activeMessages(), *newLLMmessage)
		estimatedTokens := a.contextManager.EstimateTokens(pendingMessages, a.llmToolDefinitions)
		a.logger.Debug("Preflight context estimate: %d tokens (threshold: %d, multiplier: %.2f)",
			estimatedTokens, a.contextManager.ContextWindow()-a.contextManager.ReservedTokens(), a.contextManager.TokenEstimateMultiplier())
		if a.contextManager.IsCompactionRequired(pendingMessages, a.llmToolDefinitions) {
			result, err := a.compactContext(ctx, newEvent.Originator.ID, e.Originator.ID, e.Originator.Version, "preflight", newLLMmessage.Content)
			if err != nil {
				return nil, err
			}
			preflightCompacted = result != nil && result.Compacted
		}
	}

	if retryingInterruptedTurn {
		// The previous attempt was repaired with a terminal interruption so the
		// stored context remains valid. Persist the repeated user turn as well;
		// this keeps a later successful response valid after session restore.
		if err := a.AppendUserMessage(newEvent); err != nil {
			return nil, fmt.Errorf("failed to append retry user message to context session store: %w", err)
		}
	} else if !processed && !inContext {
		if err := a.AppendUserMessage(newEvent); err != nil {
			return nil, fmt.Errorf("failed to append user message to context session store: %w", err)
		}
	} else if len(a.llmMessages) > 0 {
		// After restart RestoreContext already includes this pending user message.
		// runLLmLoop appends newLLMmessage, so remove the restored copy first.
		if inContext && !processed {
			if preflightCompacted {
				a.removeActiveMessage(*newLLMmessage)
			} else {
				a.rollbackActiveMessagesBefore(*newLLMmessage)
			}
		} else {
			last := a.llmMessages[len(a.llmMessages)-1]
			if last.Role == newLLMmessage.Role && last.Content == newLLMmessage.Content {
				a.llmMessages = a.llmMessages[:len(a.llmMessages)-1]
			}
		}
	}
	userPersisted = true

	toolCtx := tools.WithSendFileMessageID(ctx, userMessage.MessageID)
	toolCtx = tools.WithActorMetadata(toolCtx, tools.ActorMetadata{
		Adapter:   userMessage.Adapter,
		ChannelID: userMessage.ChannelID,
		UserID:    userMessage.UserID,
		MessageID: userMessage.MessageID,
	})
	if a.subagentModelResolver != nil {
		toolCtx = tools.WithLocalImageModelResolver(toolCtx, a.resolveLocalImageModel)
	}
	var idleRequest llm.CapturedRequest
	captureRequest, idleGeneration := a.idleRequestCapture(&idleRequest)
	resp, err := a.Run(toolCtx, AgentTurn{
		OriginatorID:            newEvent.Originator.ID,
		ParentOriginatorID:      e.Originator.ID,
		ParentOriginatorVersion: e.Originator.Version,
		Message:                 *newLLMmessage,
		Stop:                    stop,
		captureRequest:          captureRequest,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		if recoveryErr := a.finalizeInterruptedTurn(newEvent.Originator.ID, e.Originator.ID, e.Originator.Version, userMessage.MessageID, classifyRecoveryReason(err)); recoveryErr != nil {
			return nil, fmt.Errorf("failed to run llm loop: %w; additionally failed to persist interruption recovery: %v", err, recoveryErr)
		}
		return nil, fmt.Errorf("failed to run llm loop: %w", err)
	}
	agentEvent, err := a.convertLLMMessageToEventsResponse(e.Originator.ID, userMessage.MessageID, resp.Message)
	if err != nil {
		return nil, fmt.Errorf("failed to convert llm message to event: %w", err)
	}

	if err := a.eventSessionStore.Append(agentEvent); err != nil {
		return nil, fmt.Errorf("failed to append agent event to event session store: %w", err)
	}

	if ctx.Err() == nil && a.contextManager != nil && a.contextManager.IsCompactionRequired(a.nextTurnHistory(), a.llmToolDefinitions) {
		result, err := a.compactContext(ctx, newEvent.Originator.ID, e.Originator.ID, e.Originator.Version, "post-response", newLLMmessage.Content)
		if err != nil {
			if ctx.Err() != nil {
				return resp, nil
			}
			return nil, err
		}
		if result != nil && result.Compacted {
			return resp, nil
		}
	}

	a.scheduleIdleCompaction(idleRequest, resp.Message, idleGeneration)
	return resp, nil
}

func agentTurnStatus(err error, ctx context.Context) string {
	if err == nil {
		return eventing.AgentTurnSucceeded
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return eventing.AgentTurnTimedOut
	}
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		return eventing.AgentTurnCancelled
	}
	return eventing.AgentTurnFailed
}

func (a *AgentSession) SwitchModel(provider llm.Provider, contextWindow, reservedTokens, keepRecentTokens int, summaryTokens ...int) error {
	release, err := a.HoldIdleCompaction(context.Background())
	if err != nil {
		return err
	}
	defer release()
	return a.AgentLoop.SwitchModel(provider, contextWindow, reservedTokens, keepRecentTokens, summaryTokens...)
}

func (a *AgentSession) SwitchRuntime(registry *tools.Registry, prompt string) error {
	release, err := a.HoldIdleCompaction(context.Background())
	if err != nil {
		return err
	}
	defer release()
	return a.AgentLoop.SwitchRuntime(registry, prompt)
}

func (a *AgentLoop) SwitchModel(provider llm.Provider, contextWindow, reservedTokens, keepRecentTokens int, summaryTokens ...int) error {
	if provider == nil {
		return fmt.Errorf("llm provider is required")
	}
	if a == nil {
		return fmt.Errorf("agent loop is required")
	}
	a.llmProviderMu.Lock()
	a.llmProvider = provider
	a.llmProviderMu.Unlock()
	if a.contextManager != nil {
		summaryTokenLimit := 0
		if len(summaryTokens) > 0 {
			summaryTokenLimit = summaryTokens[0]
		}
		a.contextManager.SetLimits(contextWindow, reservedTokens, keepRecentTokens, summaryTokenLimit)
	}
	return nil
}

func (a *AgentLoop) SwitchRuntime(toolRegistry *tools.Registry, systemPrompt string) error {
	if toolRegistry == nil {
		return fmt.Errorf("tool registry is required")
	}
	if a == nil {
		return fmt.Errorf("agent loop is required")
	}
	// Background commands read the registry outside the execution lock.
	a.toolRegistryMu.Lock()
	a.toolRegistry = toolRegistry
	a.toolRegistryMu.Unlock()
	a.llmToolDefinitions = toolRegistry.ToolDefinitions()
	a.systemPrompt = systemPrompt
	return nil
}

// SwitchSessionRuntime replaces a top-level session's tools and creates a new
// execution supervisor. ACP uses this when filesystem policy changes.
func (a *AgentSession) SwitchSessionRuntime(toolRegistry *tools.Registry, systemPrompt string) error {
	if a == nil {
		return fmt.Errorf("agent session is required")
	}
	if toolRegistry == nil {
		return fmt.Errorf("tool registry is required")
	}
	release, err := a.HoldIdleCompaction(context.Background())
	if err != nil {
		return err
	}
	defer release()
	if a.ownsSessionExecution && a.toolRegistry != nil {
		_ = a.toolRegistry.CloseSessionExecution()
	}
	bound, owned := toolRegistry.ForNewTopLevelSession().BindSessionExecution()
	bound = bound.WithSessionToolsFrom(a.toolRegistry)
	a.ownsSessionExecution = owned
	return a.SwitchRuntime(bound, systemPrompt)
}

// SetSubagentSystemPrompt sets the prompt of child sessions whose agent file
// has none; see SessionParams.SubagentSystemPrompt. Call it with the prompt
// passed to SwitchSessionRuntime when that prompt is rebuilt.
func (a *AgentSession) SetSubagentSystemPrompt(prompt string) {
	a.subagentSystemPrompt = prompt
}

func (a *AgentSession) NewChildSession(prefix string) (*AgentSession, error) {
	return a.NewChildSessionWithOptions(ChildSessionOptions{Prefix: prefix})
}

func (a *AgentSession) NewSiblingSession(channelID string) (*AgentSession, error) {
	if channelID == "" {
		return nil, fmt.Errorf("channel id is required")
	}
	baseRegistry := a.toolRegistry.WithoutSessionTools().ForNewTopLevelSession()
	sibling, err := NewAgentSession(a.adapterType, channelID, SessionParams{
		BaseDir:               a.baseDir,
		WorkspaceDir:          a.workspaceDir,
		Logger:                a.logger,
		Provider:              a.currentProvider(),
		ToolRegistry:          baseRegistry,
		SystemPrompt:          a.systemPrompt,
		SubagentSystemPrompt:  a.subagentSystemPrompt,
		ContextWindow:         a.ContextWindow(),
		ReservedTokens:        a.ReservedTokens(),
		KeepRecentTokens:      a.KeepRecentTokens(),
		SummaryTokens:         a.SummaryTokens(),
		InMemorySessionStore:  a.inMemorySessionStore,
		DisableContextManager: a.disableContextManager,
		DisableTasks:          a.disableTasks,
		PermissionTimeout:     a.permissionTimeout,
		DisableCurrentDate:    a.disableCurrentDate,
		Now:                   a.dates.clock(),
	})
	if err != nil {
		return nil, err
	}
	sibling.inheritAgents(a)
	sibling.installSubagentControlTools()
	sibling.SetAllowedAgents(a.AllowedAgents())
	sibling.SetSubagentModelResolver(a.subagentModelResolver)
	sibling.SetLoopGuard(a.LoopGuard())
	sibling.inheritHooks(a)
	a.integrationMu.Lock()
	factories := append([]sessiontools.Factory(nil), a.integrationFactories...)
	a.integrationMu.Unlock()
	for _, factory := range factories {
		if err := sibling.InstallIntegration(factory); err != nil {
			_ = sibling.Close()
			return nil, err
		}
	}
	return sibling, nil
}

func (a *AgentSession) NewChildSessionWithOptions(opts ChildSessionOptions) (*AgentSession, error) {
	prefix := opts.Prefix
	if prefix == "" {
		prefix = "child"
	}
	channelID := opts.ResumeChannelID
	if channelID == "" {
		channelID = fmt.Sprintf("%s-%s-%d", a.channelId, prefix, time.Now().UnixNano())
	}
	if err := a.reserveActiveChild(channelID); err != nil {
		return nil, err
	}
	systemPrompt := opts.SystemPrompt
	if systemPrompt == "" {
		systemPrompt = cmp.Or(a.subagentSystemPrompt, a.systemPrompt)
	}
	toolRegistry := opts.ToolRegistry
	if toolRegistry == nil {
		toolRegistry = a.toolRegistry.WithoutSessionTools()
	} else if opts.IsolatedExecution {
		toolRegistry = toolRegistry.WithoutSessionTools().ForNewTopLevelSession()
	} else {
		toolRegistry = toolRegistry.WithoutSessionTools().ShareSessionExecutionFrom(a.toolRegistry)
	}
	open := func() (*AgentSession, error) {
		return NewAgentSession(a.adapterType, channelID, SessionParams{
			BaseDir:               a.baseDir,
			WorkspaceDir:          a.workspaceDir,
			Logger:                a.logger,
			Provider:              a.currentProvider(),
			ToolRegistry:          toolRegistry,
			SystemPrompt:          systemPrompt,
			ContextWindow:         a.ContextWindow(),
			ReservedTokens:        a.ReservedTokens(),
			KeepRecentTokens:      a.KeepRecentTokens(),
			SummaryTokens:         a.SummaryTokens(),
			InMemorySessionStore:  a.inMemorySessionStore,
			DisableContextManager: a.disableContextManager,
			DisableTasks:          a.disableTasks,
			PermissionTimeout:     a.permissionTimeout,
			ChildSession:          true,
			DisableCurrentDate:    a.disableCurrentDate,
			Now:                   a.dates.clock(),
		})
	}
	child, err := open()
	if err == nil && opts.ResumeChannelID != "" {
		var ended bool
		if ended, err = child.endUnfinishedTurn(); err != nil {
			_ = child.Close()
		} else if ended {
			// Restoring trimmed the unfinished turn from memory, so the ending
			// just written only takes effect in a fresh restore.
			_ = child.Close()
			child, err = open()
		}
	}
	if err != nil {
		a.releaseActiveChild(channelID)
		return nil, err
	}
	child.onClose = func() { a.releaseActiveChild(channelID) }
	child.nonInteractivePermissions = opts.NonInteractivePermissions
	child.inheritAgents(a)
	child.SetAllowedAgents(a.AllowedAgents())
	child.SetSubagentModelResolver(a.subagentModelResolver)
	child.SetLoopGuard(a.LoopGuard())
	child.inheritHooks(a)
	return child, nil
}

// endUnfinishedTurn gives the session's last turn a controlled-interruption
// ending if its process died before writing one, and reports whether it did.
//
//	[prev][assistant tool call][x missing tool result]
//	[prev][assistant tool call][repair tool result][interrupted assistant response]
func (a *AgentSession) endUnfinishedTurn() (bool, error) {
	events, err := a.contextSessionStore.GetAllContextEvents(a.channelId)
	if err != nil {
		return false, fmt.Errorf("read context events: %w", err)
	}
	var last *eventing.LLMUserMessage
	for _, event := range events {
		if event.EventType != eventing.LLMUserMessageCreated {
			continue
		}
		var payload eventing.LLMUserMessage
		if json.Unmarshal([]byte(event.Payload), &payload) == nil {
			last = &payload
		}
	}
	if last == nil {
		return false, nil
	}
	if err := a.finalizeInterruptedTurn(a.channelId, last.ParentOriginatorID, last.ParentOriginatorVersion, "", eventing.SubagentStopProcessExit); err != nil {
		return false, err
	}
	after, err := a.contextSessionStore.GetAllContextEvents(a.channelId)
	if err != nil {
		return false, fmt.Errorf("read context events: %w", err)
	}
	return len(after) != len(events), nil
}

// reserveActiveChild records id as open until it closes, which is how
// SubagentRuns tells a run still going from one its process lost, and keeps a
// child from being opened twice.
func (a *AgentSession) reserveActiveChild(id string) error {
	a.activeChildrenMu.Lock()
	defer a.activeChildrenMu.Unlock()
	if _, active := a.activeChildren[id]; active {
		return fmt.Errorf("child session %s is already running", id)
	}
	if a.activeChildren == nil {
		a.activeChildren = make(map[string]struct{})
	}
	a.activeChildren[id] = struct{}{}
	return nil
}

func (a *AgentSession) releaseActiveChild(id string) {
	a.activeChildrenMu.Lock()
	defer a.activeChildrenMu.Unlock()
	delete(a.activeChildren, id)
}

func (a *AgentSession) childActive(id string) bool {
	a.activeChildrenMu.Lock()
	defer a.activeChildrenMu.Unlock()
	_, active := a.activeChildren[id]
	return active
}

func (a *AgentLoop) run(ctx context.Context, turn AgentTurn) (*llm.Response, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, err := a.toolRegistry.WithWebSearchTurn(ctx)
	if err != nil {
		return nil, err
	}
	originatorID := turn.OriginatorID
	parentOriginatorID := turn.ParentOriginatorID
	parentOriginatorVersion := turn.ParentOriginatorVersion
	newMessage := turn.Message
	summary := turn.Summary
	stop := turn.Stop
	provider := a.currentProvider()
	a.logModel(provider)
	// Schedules, subagents and the main session can run at once, so every
	// -v line from this loop names the model it belongs to.
	modelTag := "[" + provider.GetModel() + "]"
	requestKind := modelTag + " llm"
	if summary {
		requestKind = modelTag + " summary"
	}

	var cumulativePrompt, cumulativeCompletion, cumulativeTotal int64

	// we don't need to save this one since it's already saved pre calling
	var messages []llm.Message
	if summary {
		messages = []llm.Message{newMessage}
	} else {
		messages = a.activeMessages()
		messages = append(messages, newMessage)
		a.setActiveMessages(messages)
	}
	consecutiveEmptyResponses := 0
	contextSizeRecoveries := 0
	// stops tracks Stop hook blocks this turn.
	var stops stopState
	loopGuard := a.newTurnLoopGuard(messages, summary)
	for iteration := 1; ; iteration++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if stopRequested(stop) {
			return nil, ErrGracefulStop
		}

		var toolDefs []llm.ToolDefinition
		var systemPrompt string
		if !summary {
			toolDefs = withAskUser(ctx, a.toolRegistry, a.llmToolDefinitions)
			systemPrompt = a.systemPrompt
			if iteration > 1 && a.contextManager != nil && a.contextManager.IsCompactionRequired(loopGuard.request(messages), toolDefs) {
				compactTurn := func() (bool, error) {
					activeResult, err := a.compactActiveToolChainContext(ctx, originatorID, parentOriginatorID, parentOriginatorVersion, "active-tool-chain-mid-loop", newMessage.Content)
					if err != nil || activeResult == nil || !activeResult.Compacted {
						return false, err
					}
					messages = a.activeMessages()
					a.setActiveMessages(messages)
					a.logger.Debug("Iteration %d: active tool-chain compacted context before LLM request: before=%d after=%d",
						iteration, activeResult.BeforeTokens, activeResult.AfterTokens)
					return true, nil
				}
				// Folding in older turns alone would buy only a few steps when the
				// current turn is long. One summary of the turn's older steps also
				// folds in the earlier turns and the previous summary.
				compacted := false
				if turnTokens, long := a.currentTurnOutgrowsKeepRecent(messages); long {
					a.logger.Info("Iteration %d: compacting the current turn's tool calls: current_turn=%d keep_recent=%d",
						iteration, turnTokens, a.contextManager.KeepRecentTokens())
					var err error
					if compacted, err = compactTurn(); err != nil {
						return nil, err
					}
				}
				if !compacted {
					result, err := a.compactContext(ctx, originatorID, parentOriginatorID, parentOriginatorVersion, "mid-loop", newMessage.Content)
					if err != nil {
						return nil, err
					}
					if result != nil && result.Compacted {
						messages = a.activeMessages()
						a.setActiveMessages(messages)
						a.logger.Debug("Iteration %d: compacted context before LLM request: before=%d after=%d",
							iteration, result.BeforeTokens, result.AfterTokens)
					}
					estimatedTokens := a.contextManager.EstimateTokens(loopGuard.request(messages), toolDefs)
					threshold := a.contextManager.ContextWindow() - a.contextManager.ReservedTokens()
					if estimatedTokens > threshold {
						a.logger.Info("Iteration %d: request remains above threshold after compacting older turns: calibrated=%d threshold=%d; compacting the current turn's tool calls",
							iteration, estimatedTokens, threshold)
						if _, err := compactTurn(); err != nil {
							return nil, err
						}
					}
				}
			}
		}

		if loopGuard.wrappingUp() {
			toolDefs = nil
		}

		requestMessages := loopGuard.request(messages)
		requestEstimate := 0
		contextEstimate := 0
		if a.contextManager != nil && !summary {
			requestEstimate = a.contextManager.EstimateRawTokens(requestMessages, toolDefs)
			contextEstimate = a.contextManager.EstimateTokens(requestMessages, toolDefs)
			a.logger.Info("%s #%d → ~%d tokens msgs=%d", requestKind, iteration, contextEstimate, len(requestMessages))
			a.logger.Debug("Iteration %d: raw request tokens=%d multiplier=%.2f",
				iteration, requestEstimate, a.contextManager.TokenEstimateMultiplier())
		} else {
			a.logger.Info("%s #%d → msgs=%d", requestKind, iteration, len(messages))
		}
		requestStart := time.Now()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		requestCtx := llm.WithRetryHandler(ctx, func(info llm.RetryInfo) {
			if !summary {
				a.publishAssistantDelta("", true)
			}
			a.publishLLMRetry(originatorID, parentOriginatorID, parentOriginatorVersion, info)
		})
		requestCtx = llm.WithReasoningHandler(requestCtx, func(update llm.ReasoningUpdate) {
			a.publishLLMReasoning(originatorID, parentOriginatorID, parentOriginatorVersion, update)
		})
		if !summary && turn.captureRequest != nil {
			requestCtx = llm.WithRequestCapture(requestCtx, turn.captureRequest)
			requestCtx = llm.WithRequestTokenEstimate(requestCtx, contextEstimate)
		}
		if !summary {
			a.publishLLMReasoningStarted(originatorID, parentOriginatorID, parentOriginatorVersion)
		}
		result, err := llm.ChatContext(requestCtx, provider, systemPrompt, requestMessages, toolDefs, func(delta string) {
			if !summary {
				a.publishAssistantDelta(delta, false)
			}
		})
		if !summary {
			a.publishLLMReasoning(originatorID, parentOriginatorID, parentOriginatorVersion, llm.ReasoningUpdate{Done: true})
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			a.logger.Info("%s #%d ← %s error: %v", requestKind, iteration, formatDuration(time.Since(requestStart)), err)
			if !summary {
				a.publishAssistantDelta("", true)
			}
			if !summary && a.contextManager != nil && contextSizeRecoveries < maxContextSizeRecoveries {
				contextErr, ok := llm.ParseContextSizeError(err)
				if ok && contextErr.ContextSize > 0 {
					contextSizeRecoveries++
					if requestEstimate > 0 && contextErr.PromptTokens > 0 {
						a.contextManager.UpdateTokenCalibration(requestEstimate, int64(contextErr.PromptTokens))
					}
					a.logger.Info("Iteration %d: provider rejected request for context size; compacting and retrying once: prompt_tokens=%d provider_context=%d configured_context=%d",
						iteration, contextErr.PromptTokens, contextErr.ContextSize, a.contextManager.ContextWindow())
					result, compactErr := a.compactContext(ctx, originatorID, parentOriginatorID, parentOriginatorVersion, "context-size-retry", newMessage.Content)
					if compactErr != nil {
						return nil, compactErr
					}
					compacted := result != nil && result.Compacted
					if !compacted || a.contextManager.IsCompactionRequired(a.activeMessages(), toolDefs) {
						activeResult, activeErr := a.compactActiveToolChainContext(ctx, originatorID, parentOriginatorID, parentOriginatorVersion, "active-tool-chain-context-size-retry", newMessage.Content)
						if activeErr != nil {
							return nil, activeErr
						}
						compacted = compacted || (activeResult != nil && activeResult.Compacted)
					}
					if compacted {
						a.removeActiveMessage(newMessage)
						messages = a.activeMessages()
						messages = append(messages, newMessage)
						a.setActiveMessages(messages)
					}

					trimPromptTokens := contextErr.PromptTokens
					if compacted {
						// The provider token count describes the rejected pre-compaction
						// request. After rebuilding the context, rely on the newly
						// calibrated estimate instead of forcing an unnecessary trim.
						trimPromptTokens = 0
					}
					trimmed, trimmedOK := a.trimActiveMessagesForContextSizeRetry(messages, toolDefs, contextErr.ContextSize, trimPromptTokens)
					if !trimmedOK {
						return nil, err
					}
					beforeTokens := a.contextManager.EstimateTokens(messages, toolDefs)
					afterTokens := a.contextManager.EstimateTokens(trimmed, toolDefs)
					if afterTokens < beforeTokens {
						a.logger.Info("Iteration %d: emergency-trimmed active context for context-size retry: before=%d after=%d provider_context=%d",
							iteration, beforeTokens, afterTokens, contextErr.ContextSize)
					}
					messages = trimmed
					a.setActiveMessages(messages)
					continue
				}
			}
			if !summary && a.contextManager != nil {
				if contextErr, ok := llm.ParseContextSizeError(err); ok && contextErr.ContextSize > 0 {
					a.logger.Info("Iteration %d: provider rejected request for context size but recovery limit is exhausted: prompt_tokens=%d provider_context=%d recoveries=%d",
						iteration, contextErr.PromptTokens, contextErr.ContextSize, contextSizeRecoveries)
				}
			}
			return nil, err
		}
		contextSizeRecoveries = 0
		result = normalizeLLMResponse(result)
		a.resolveToolCallNames(&result)
		speed := result.Speed()
		a.logger.Info("%s #%d ← %s prompt=%d completion=%d reasoning=%d tok/s=%.1f ttft=%dms %s", requestKind, iteration, formatDuration(time.Since(requestStart)),
			result.Usage.PromptTokens, result.Usage.CompletionTokens, result.Usage.ReasoningTokens, speed.TokensPerSecond, speed.TTFTMs, describeResponse(result))
		if a.contextManager != nil && !summary && requestEstimate > 0 && result.Usage.PromptTokens > 0 {
			beforeMultiplier := a.contextManager.TokenEstimateMultiplier()
			a.contextManager.UpdateTokenCalibration(requestEstimate, result.Usage.PromptTokens)
			afterMultiplier := a.contextManager.TokenEstimateMultiplier()
			a.logger.Debug("Iteration %d: actual prompt tokens=%d estimated=%d multiplier %.2f -> %.2f",
				iteration, result.Usage.PromptTokens, requestEstimate, beforeMultiplier, afterMultiplier)
		}

		cumulativePrompt += result.Usage.PromptTokens
		cumulativeCompletion += result.Usage.CompletionTokens
		cumulativeTotal += result.Usage.TotalTokens

		if isEmptyLLMResponse(result) {
			consecutiveEmptyResponses++
			if consecutiveEmptyResponses == 1 && a.contextManager != nil && !summary && a.contextManager.IsCompactionRequired(messages, toolDefs) {
				activeResult, activeErr := a.compactActiveToolChainContext(ctx, originatorID, parentOriginatorID, parentOriginatorVersion, "active-tool-chain-empty-response", newMessage.Content)
				if activeErr != nil {
					return nil, activeErr
				}
				if activeResult != nil && activeResult.Compacted {
					messages = a.activeMessages()
					a.setActiveMessages(messages)
					consecutiveEmptyResponses = 0
					a.logger.Debug("Iteration %d: active tool-chain compacted context after empty response: before=%d after=%d",
						iteration, activeResult.BeforeTokens, activeResult.AfterTokens)
					continue
				}
			}
			if consecutiveEmptyResponses >= maxConsecutiveEmptyLLMResponses {
				return nil, fmt.Errorf("LLM returned empty response %d consecutive times", consecutiveEmptyResponses)
			}
			a.logger.Warn("Iteration %d: LLM returned empty response (no content, no tool calls), retrying", iteration)
			continue
		}
		consecutiveEmptyResponses = 0

		if err := ctx.Err(); err != nil {
			return nil, err
		}
		messages = append(messages, result.Message)
		if len(result.ToolCalls) > 0 {
			stops.progressed()
		}

		if len(result.ToolCalls) == 0 {
			// Update llmMessages BEFORE emitting the event so that TUI handlers
			// see the latest context when calling EstimatedContextTokens().
			if !summary {
				a.setActiveMessages(messages)
			}

			// A Stop hook can keep the turn going: the answer stays as an
			// ordinary assistant message and the hook's reason goes to the
			// model as the next user message. After a run of blocks the turn
			// ends anyway, so a hook can't loop forever.
			if note, ok := a.stopHookFeedback(ctx, summary, result.Message.Content, &stops); ok {
				a.appendStopContinuation(
					eventing.NewLLMAgentMessageWithReasoning(originatorID, parentOriginatorID, parentOriginatorVersion, result.Message, result.Usage, cumulativeTotal, result.ReasoningSummary, speed, a.tokenEstimateMultiplier()),
					eventing.NewLLMUserMessage(originatorID, parentOriginatorID, parentOriginatorVersion, note))
				messages = append(messages, note)
				a.setActiveMessages(messages)
				continue
			}

			// save at this point the response to the context store
			var agentResponseEvent *types.Event
			if !summary {
				agentResponseEvent = eventing.NewLLMAgentResponseWithReasoning(originatorID, parentOriginatorID, parentOriginatorVersion, result.Message, result.Usage, cumulativeTotal, result.ReasoningSummary, speed, a.tokenEstimateMultiplier())
			} else {
				agentResponseEvent = eventing.NewLLMAgentSummaryResponse(originatorID, parentOriginatorID, parentOriginatorVersion, result.Message, result.Usage, cumulativeTotal)
			}

			_, err = a.contextSessionStore.AppendAgentResponse(agentResponseEvent)
			if err != nil {
				a.logger.Warn("Failed to append agent response to context store: %v", err)
			}

			return &result, nil
		}

		// Persist the intermediate assistant message (with tool calls)
		if !summary {
			a.setActiveMessages(messages)
		}
		loopGuard.observeResponse(result, cumulativeTotal)
		agentMessageEvent := eventing.NewLLMAgentMessageWithReasoning(originatorID, parentOriginatorID, parentOriginatorVersion, result.Message, result.Usage, cumulativeTotal, result.ReasoningSummary, speed, a.tokenEstimateMultiplier())
		if _, err := a.contextSessionStore.AppendAgentMessage(agentMessageEvent); err != nil {
			a.logger.Warn("Failed to append agent message to context store: %v", err)
		}

		for i, tc := range result.ToolCalls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// The loop guard judges once per batch, on its last result, so it
			// sees the whole batch before the next request.
			lastInBatch := i == len(result.ToolCalls)-1
			a.logger.Debug("Iteration %d: tool call %s (id: %s) arguments: %s", iteration, tc.Name, tc.ID, tc.Arguments)
			toolStart := time.Now()

			toolCtx := ctx
			grantedPermissions := map[string]bool{}
			var toolCallRes llm.Message
			var err error
			// Permission rules and PreToolUse hooks run once per call, before
			// the sandbox; a sandbox refusal is still asked about below.
			runCall, hookContext, hookErr := tc, "", error(nil)
			hooksApply := !summary && !loopGuard.wrappingUp() && (a.toolRegistry == nil || a.toolRegistry.IsToolEnabled(tc.Name))
			if hooksApply {
				runCall, hookContext, hookErr = a.preToolUse(ctx, tc)
				var stopErr *HookStopError
				if errors.As(hookErr, &stopErr) {
					return nil, hookErr
				}
			}
			for {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if loopGuard.wrappingUp() {
					// The request went without tools; a provider that still
					// returns calls doesn't get them run.
					err = errors.New("not run: the loop guard ended tool use for this turn; reply with your final answer")
				} else if !summary && a.toolRegistry != nil && !a.toolRegistry.IsToolEnabled(tc.Name) {
					offered := toolDefs
					if len(offered) == 0 {
						offered = a.llmToolDefinitions
					}
					err = a.toolRegistry.UnavailableToolError(tc.Name, offered)
				} else if hookErr != nil {
					err = hookErr
				} else if !summary && tc.Name == updateTasksToolName {
					toolCallRes, err = a.handleUpdateTasksToolCall(originatorID, parentOriginatorID, parentOriginatorVersion, runCall)
				} else if !summary && tc.Name == listTasksToolName {
					toolCallRes, err = a.handleListTasksToolCall(runCall)
				} else {
					toolCallRes, err = a.toolRegistry.HandleToolCallContext(toolCtx, runCall)
				}
				if hookErr != nil {
					break
				}
				permissionErr, approvable := tools.AsPermissionError(err)
				if !approvable || summary {
					break
				}
				grantKey := permissionErr.Capability + "\x00" + permissionErr.Target
				if grantedPermissions[grantKey] {
					err = fmt.Errorf("approved permission did not satisfy tool request: %s", permissionErr.Target)
					break
				}
				allowed, requestErr := tools.RequestPermission(ctx, tc, permissionErr)
				// A request with a fallback leaves the tool's ordinary result
				// in place when the user declines or cannot be asked, so the
				// model never learns that an approval was possible.
				if permissionErr.Fallback != nil && (!allowed && requestErr == nil || errors.Is(requestErr, tools.ErrPermissionApprovalUnavailable)) {
					toolCallRes, err = *permissionErr.Fallback, nil
					break
				}
				if requestErr != nil {
					err = requestErr
					break
				}
				if !allowed && permissionsAutoDenied(ctx) {
					err = fmt.Errorf("permission denied: %s (background subagents cannot ask for approval; work without it or report what you need)", permissionErr.Target)
					break
				}
				if !allowed && a.hooksDontAsk() {
					err = fmt.Errorf("permission denied: %s (%s)", permissionErr.Target, dontAskDenial)
					break
				}
				if !allowed {
					err = fmt.Errorf("permission denied by user: %s", permissionErr.Target)
					break
				}
				toolCtx = tools.WithPermissionGrant(toolCtx, permissionErr.Capability, permissionErr.Target, permissionErr.Recursive)
				grantedPermissions[grantKey] = true
			}
			if err != nil {
				if ctx.Err() != nil {
					if toolCallRes.Content != "" {
						partial := eventing.NewLLMToolCallRecoveryResultWithMessage(originatorID, parentOriginatorID, parentOriginatorVersion, eventing.NewRecoveryID(), classifyRecoveryReason(ctx.Err()), tc, toolCallRes.Content)
						if _, saveErr := a.contextSessionStore.AppendToolResult(partial); saveErr != nil {
							return nil, errors.Join(ctx.Err(), saveErr)
						}
						a.appendActiveMessage(llm.Message{Role: llm.RoleTool, ToolCallID: tc.ID, Content: toolCallRes.Content})
					}
					return nil, errors.Join(ctx.Err(), err)
				}
				a.logger.Info("%s tool %s error %s %s: %v", modelTag, tc.Name, formatDuration(time.Since(toolStart)), toolArgSummary(tc.Arguments), err)
				contentErr := withHookContext(fmt.Sprintf("error: %v", err), hookContext)
				var hookStopErr error
				if hooksApply && hookErr == nil {
					contentErr, hookStopErr = a.postToolUse(ctx, runCall, contentErr, true, time.Since(toolStart))
				}
				toolCallMessage := llm.Message{
					Role:       llm.RoleTool,
					Content:    contentErr,
					ToolCallID: tc.ID,
				}
				loopGuard.afterToolResult(ctx, a, tc, contentErr, true, lastInBatch)
				if !summary {
					toolCallMessage.Content = a.dates.stamp(toolCallMessage.Content)
				}

				messages = append(messages, toolCallMessage)
				if !summary {
					a.setActiveMessages(messages)
				}
				toolCallResultErrEvent := eventing.NewLLMToolCallResult(originatorID, parentOriginatorID, parentOriginatorVersion, tc, contentErr, "", toolCallMessage)
				if _, err := a.contextSessionStore.AppendToolResult(toolCallResultErrEvent); err != nil {
					a.logger.Warn("Failed to append tool call result to context store: %v", err)
				}
				if hookStopErr != nil {
					return nil, hookStopErr
				}
				if stopRequested(stop) {
					return nil, ErrGracefulStop
				}
				continue
			}

			a.logger.Info("%s tool %s ok %s %dB %s", modelTag, tc.Name, formatDuration(time.Since(toolStart)), len(toolCallRes.Content), toolArgSummary(tc.Arguments))
			toolCallRes.Content = withHookContext(toolCallRes.Content, hookContext)
			var hookStopErr error
			if hooksApply {
				toolCallRes.Content, hookStopErr = a.postToolUse(ctx, runCall, toolCallRes.Content, false, time.Since(toolStart))
			}
			loopGuard.afterToolResult(ctx, a, tc, toolCallRes.Content, false, lastInBatch)
			if !summary {
				toolCallRes.Content = a.dates.stamp(toolCallRes.Content)
			}
			messages = append(messages, toolCallRes)
			if !summary {
				a.setActiveMessages(messages)
			}
			// save point, save the success tool call, might need to also save into a file if output too big
			toolCallResultEvent := eventing.NewLLMToolCallResult(originatorID, parentOriginatorID, parentOriginatorVersion, tc, "", "", toolCallRes)
			if _, err := a.contextSessionStore.AppendToolResult(toolCallResultEvent); err != nil {
				a.logger.Warn("Failed to append tool call result to context store: %v", err)
			}
			if hookStopErr != nil {
				return nil, hookStopErr
			}
			if stopRequested(stop) {
				return nil, ErrGracefulStop
			}
		}

		if stopRequested(stop) {
			return nil, ErrGracefulStop
		}
	}
}

// logModel names the model at Info only when it changes mid-session; the
// startup line already named the first one.
func (a *AgentLoop) logModel(provider llm.Provider) {
	desc := provider.GetModel() + " endpoint=" + provider.GetBaseURL()
	if reasoningProvider, ok := provider.(llm.ReasoningProvider); ok {
		if reasoningEffort := strings.TrimSpace(reasoningProvider.ReasoningEffort()); reasoningEffort != "" {
			desc += " reasoning=" + reasoningEffort
		}
	}
	a.llmProviderMu.Lock()
	previous := a.loggedModel
	a.loggedModel = desc
	a.llmProviderMu.Unlock()
	switch {
	case previous == "":
		a.logger.Debug("model %s", desc)
	case previous != desc:
		a.logger.Info("model switched to %s", desc)
	}
}

func describeResponse(result llm.Response) string {
	if len(result.ToolCalls) == 0 {
		return "done"
	}
	names := make([]string, 0, len(result.ToolCalls))
	for _, tc := range result.ToolCalls {
		names = append(names, tc.Name)
	}
	return "tools=[" + strings.Join(names, ", ") + "]"
}

func formatDuration(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	if d < time.Second {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(100 * time.Millisecond).String()
}

// toolArgSummaryKeys are the argument fields that best identify a tool call,
// in the order they are tried.
var toolArgSummaryKeys = []string{"command", "file_path", "path", "pattern", "url", "query", "name", "description"}

// toolArgSummary picks one identifying argument for the -v tool line, cut to
// a single short line; full arguments are logged at -vv.
func toolArgSummary(arguments string) string {
	var args map[string]any
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return ""
	}
	for _, key := range toolArgSummaryKeys {
		value, ok := args[key].(string)
		if !ok || strings.TrimSpace(value) == "" {
			continue
		}
		value = strings.Join(strings.Fields(value), " ")
		const maxLen = 80
		if runes := []rune(value); len(runes) > maxLen {
			value = string(runes[:maxLen-1]) + "…"
		}
		return value
	}
	return ""
}

func (a *AgentLoop) tokenEstimateMultiplier() float64 {
	if a.contextManager == nil {
		return 0
	}
	return a.contextManager.TokenEstimateMultiplier()
}

func (a *AgentLoop) publishLLMRetry(originatorID, parentOriginatorID string, parentOriginatorVersion uint64, info llm.RetryInfo) {
	delay := info.Delay.Round(time.Second)
	if delay <= 0 {
		delay = info.Delay
	}
	message := fmt.Sprintf("LLM request failed; retrying in %s (attempt %d).", delay, info.Attempt+1)
	if info.RateLimited {
		message = fmt.Sprintf("Provider rate limit exceeded; retrying in %s (attempt %d).", delay, info.Attempt+1)
	}
	errStr := ""
	if info.Error != nil {
		errStr = info.Error.Error()
	}
	event := eventing.NewLLMRequestRetry(originatorID, parentOriginatorID, parentOriginatorVersion, info.Attempt, info.Delay, info.RateLimited, message, errStr)
	if err := a.contextSessionStore.PublishEvent(event); err != nil {
		a.logger.Warn("Failed to publish LLM retry event: %v", err)
	}
}

func (a *AgentSession) finalizeInterruptedTurn(originatorID, parentOriginatorID string, parentOriginatorVersion uint64, inReplyTo, reason string) error {
	return a.finalizeInterruptedTurnWithNotes(originatorID, parentOriginatorID, parentOriginatorVersion, inReplyTo, reason, nil)
}

func (a *AgentSession) finalizeInterruptedTurnWithNotes(originatorID, parentOriginatorID string, parentOriginatorVersion uint64, inReplyTo, reason string, notes []string) error {
	events, err := a.contextSessionStore.GetAllContextEvents(originatorID)
	if err != nil {
		return fmt.Errorf("read context events: %w", err)
	}

	pending := make(map[string]llm.ToolCall)
	pendingOrder := []string{}
	terminalExists := false
	for _, e := range events {
		switch e.EventType {
		case eventing.LLMUserMessageCreated:
			var payload eventing.LLMUserMessage
			if json.Unmarshal([]byte(e.Payload), &payload) != nil {
				continue
			}
			if payload.ParentOriginatorID != parentOriginatorID || payload.ParentOriginatorVersion != parentOriginatorVersion {
				continue
			}
			// A repeated user event starts a new attempt for the same audit
			// message. Earlier recovery events must not make this attempt look
			// terminal.
			pending = make(map[string]llm.ToolCall)
			pendingOrder = pendingOrder[:0]
			terminalExists = false
		case eventing.LLMAgentMessageCreated:
			var payload eventing.LLMAgentMessage
			if json.Unmarshal([]byte(e.Payload), &payload) != nil {
				continue
			}
			if payload.ParentOriginatorID != parentOriginatorID || payload.ParentOriginatorVersion != parentOriginatorVersion {
				continue
			}
			for _, tc := range payload.Message.ToolCalls {
				if tc.ID == "" {
					continue
				}
				if _, exists := pending[tc.ID]; !exists {
					pendingOrder = append(pendingOrder, tc.ID)
				}
				pending[tc.ID] = tc
			}
		case eventing.LLMToolCallResultCreated:
			var payload eventing.LLMToolCallResult
			if json.Unmarshal([]byte(e.Payload), &payload) != nil {
				continue
			}
			if payload.ParentOriginatorID != parentOriginatorID || payload.ParentOriginatorVersion != parentOriginatorVersion {
				continue
			}
			delete(pending, payload.Message.ToolCallID)
		case eventing.LLMToolCallRecoveryResultCreated:
			payload, decodeErr := eventing.DecodeRecoveryPayload(e)
			if decodeErr == nil && payload.InterruptedParentOriginatorID == parentOriginatorID && payload.InterruptedParentOriginatorVersion == parentOriginatorVersion {
				delete(pending, payload.ToolCallID)
			}
		case eventing.LLMAgentResponseCreated:
			var payload eventing.LLMAgentResponse
			if json.Unmarshal([]byte(e.Payload), &payload) == nil && payload.ParentOriginatorID == parentOriginatorID && payload.ParentOriginatorVersion == parentOriginatorVersion {
				terminalExists = true
			}
		case eventing.LLMAgentInterruptedResponseCreated:
			payload, decodeErr := eventing.DecodeRecoveryPayload(e)
			if decodeErr == nil && payload.InterruptedParentOriginatorID == parentOriginatorID && payload.InterruptedParentOriginatorVersion == parentOriginatorVersion {
				terminalExists = true
			}
		}
	}
	if terminalExists {
		return nil
	}

	pendingIDs := make([]string, 0, len(pendingOrder))
	for _, id := range pendingOrder {
		if _, ok := pending[id]; ok {
			pendingIDs = append(pendingIDs, id)
		}
	}

	recoveryID := eventing.NewRecoveryID()
	for _, id := range pendingIDs {
		recoveryEvent := eventing.NewLLMToolCallRecoveryResult(originatorID, parentOriginatorID, parentOriginatorVersion, recoveryID, reason, pending[id])
		if _, err := a.contextSessionStore.AppendToolResult(recoveryEvent); err != nil {
			return fmt.Errorf("append synthetic tool result: %w", err)
		}
		a.appendActiveMessage(llm.Message{
			Role:       llm.RoleTool,
			Content:    eventing.InterruptedToolResultMessage,
			ToolCallID: id,
		})
	}

	message := eventing.InterruptedAfterToolsMessage
	if len(pendingIDs) > 0 {
		message = eventing.InterruptedDuringToolsMessage
	}
	if reason == "user_cancelled" {
		message = "[The previous assistant turn was stopped by the user. Operations may have partial effects.]"
	}
	if len(notes) > 0 {
		message += "\n" + strings.Join(notes, "\n")
	}
	responseEvent := eventing.NewLLMAgentInterruptedResponse(originatorID, parentOriginatorID, parentOriginatorVersion, recoveryID, reason, message, pendingIDs)
	if _, err := a.contextSessionStore.AppendAgentResponse(responseEvent); err != nil {
		return fmt.Errorf("append interrupted assistant response: %w", err)
	}
	a.appendActiveMessage(llm.Message{Role: llm.RoleAssistant, Content: message, Synthetic: true, Interrupted: true})

	auditEvent := eventing.NewAgentInterruptedLogMessage(originatorID, "", inReplyTo, recoveryID, reason, message, pendingIDs)
	if err := a.eventSessionStore.Append(auditEvent); err != nil {
		return fmt.Errorf("append interrupted audit event: %w", err)
	}
	return nil
}

func classifyRecoveryReason(err error) string {
	if errors.Is(err, context.Canceled) {
		return "user_cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request_timeout"
	}
	if errors.Is(err, ErrGracefulStop) {
		return "graceful_stop"
	}
	var hookStop *HookStopError
	if errors.As(err, &hookStop) {
		return "hook_stopped"
	}
	return "provider_error"
}

func (a *AgentLoop) publishLLMReasoning(originatorID, parentOriginatorID string, parentOriginatorVersion uint64, update llm.ReasoningUpdate) {
	if strings.TrimSpace(update.Delta) == "" && strings.TrimSpace(update.Text) == "" && !update.Done {
		return
	}
	event := eventing.NewLLMReasoningDelta(originatorID, parentOriginatorID, parentOriginatorVersion, update.Delta, update.Text, update.Done)
	if err := a.contextSessionStore.PublishEvent(event); err != nil {
		a.logger.Warn("Failed to publish LLM reasoning update: %v", err)
	}
}

func (a *AgentLoop) publishLLMReasoningStarted(originatorID, parentOriginatorID string, parentOriginatorVersion uint64) {
	event := eventing.NewLLMReasoningStarted(originatorID, parentOriginatorID, parentOriginatorVersion)
	if err := a.contextSessionStore.PublishEvent(event); err != nil {
		a.logger.Warn("Failed to publish LLM reasoning start: %v", err)
	}
}

func normalizeLLMResponse(resp llm.Response) llm.Response {
	if resp.Message.Role == "" {
		resp.Message.Role = llm.RoleAssistant
	}
	if resp.Message.Content == "" {
		resp.Message.Content = resp.Content
	}
	if len(resp.Message.ToolCalls) == 0 {
		resp.Message.ToolCalls = append([]llm.ToolCall{}, resp.ToolCalls...)
	}
	if resp.Content == "" {
		resp.Content = resp.Message.Content
	}
	if len(resp.ToolCalls) == 0 {
		resp.ToolCalls = append([]llm.ToolCall{}, resp.Message.ToolCalls...)
	}
	return resp
}

// resolveToolCallNames rewrites near-miss tool names ("bash", "web_search")
// to the registered names before the response is saved, so the history,
// the UI and permission prompts all see the tool that actually runs, and
// the model sees the correct spelling on its next turn.
func (a *AgentLoop) resolveToolCallNames(resp *llm.Response) {
	if a.toolRegistry == nil {
		return
	}
	resolve := func(calls []llm.ToolCall) {
		for i := range calls {
			name, ok := a.toolRegistry.ResolveToolName(calls[i].Name)
			if !ok || name == calls[i].Name {
				continue
			}
			a.logger.Debug("Resolved tool name %q to %q", calls[i].Name, name)
			calls[i].Name = name
		}
	}
	resolve(resp.ToolCalls)
	resolve(resp.Message.ToolCalls)
}

func isEmptyLLMResponse(resp llm.Response) bool {
	return strings.TrimSpace(resp.Content) == "" &&
		strings.TrimSpace(resp.Message.Content) == "" &&
		len(resp.ToolCalls) == 0 &&
		len(resp.Message.ToolCalls) == 0
}

func stopRequested(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func (a *AgentSession) convertToContextEvent(ctx context.Context, e *types.Event) (*types.Event, bool, error) {
	if e.EventType != eventing.LogMessageUserCreated {
		return nil, false, nil
	}

	logMessage := eventing.LogMessage{}

	if err := json.Unmarshal([]byte(e.Payload), &logMessage); err != nil {
		return nil, false, err
	}

	// A retried or restored turn must reuse the stored copy exactly, mode
	// notice and date stamp included, so context matching by content still
	// finds it, even on a later day when a new stamp would read differently.
	// Hook context is stripped too, so a retried turn reuses the stored copy
	// instead of running its prompt hooks again.
	variants := modeNoticeVariants(logMessage.Content)
	stored, ok, err := a.StoredUserMessage(e.Originator.Version, func(s string) string { return StripHookContext(StripToolsNotice(StripDateStamp(s))) }, variants...)
	if err != nil {
		a.logger.Debug("Could not read context events to find the stored copy of a restored message; stamping it with today's date instead: %v", err)
	}
	content := stored
	if !ok {
		hookContext, err := a.promptHooks(ctx, logMessage.Content, logMessage.MessageID, logMessage.Origin)
		if err != nil {
			return nil, false, err
		}
		content = a.dates.stamp(withHookContext(a.withToolsNotice(a.withModeNotice(logMessage.Content)), hookContext))
	}
	return eventing.NewLLMUserMessage(a.channelId, e.Originator.ID, e.Originator.Version, llm.Message{Role: llm.RoleUser, Content: content}), true, nil
}

func (a *AgentSession) convertEventToLLMMessage(e *types.Event) (*llm.Message, error) {
	msg, err := eventing.EventToLLMMessage(e)
	if err != nil {
		return nil, err
	}
	return &msg, nil
}

func (a *AgentSession) convertLLMMessageToEventsResponse(originatorID, inReplyTo string, message llm.Message) (*types.Event, error) {
	if message.Role != llm.RoleAssistant {
		return nil, fmt.Errorf("message role is not assistant: %v", message)
	}

	if len(message.ToolCalls) != 0 {
		return nil, fmt.Errorf("still tool calls in final message : %+v", message.ToolCalls)
	}

	return eventing.NewAgentLogMessageInReplyToWithMetadata(originatorID, "", inReplyTo, message.Content, a.adapterType, a.channelId), nil
}

func (a *AgentLoop) rollbackActiveMessagesBefore(message llm.Message) {
	a.llmMessagesMu.Lock()
	defer a.llmMessagesMu.Unlock()
	for i := len(a.llmMessages) - 1; i >= 0; i-- {
		current := a.llmMessages[i]
		if current.Role == message.Role && current.Content == message.Content {
			a.llmMessages = cloneMessages(a.llmMessages[:i])
			return
		}
	}
}

func (a *AgentLoop) removeActiveMessage(message llm.Message) {
	a.llmMessagesMu.Lock()
	defer a.llmMessagesMu.Unlock()
	for i := len(a.llmMessages) - 1; i >= 0; i-- {
		current := a.llmMessages[i]
		if current.Role == message.Role && current.Content == message.Content {
			a.llmMessages = append(cloneMessages(a.llmMessages[:i]), cloneMessages(a.llmMessages[i+1:])...)
			return
		}
	}
}

func (a *AgentLoop) trimActiveMessagesForContextSizeRetry(messages []llm.Message, tools []llm.ToolDefinition, contextSize, promptTokens int) ([]llm.Message, bool) {
	if a.contextManager == nil || contextSize <= 0 {
		return nil, false
	}
	headroom := contextSizeRetryHeadroomTokens
	if headroom > contextSize/4 {
		headroom = contextSize / 4
	}
	if headroom < 1 {
		headroom = 1
	}
	targetTokens := contextSize - headroom
	if targetTokens <= 0 {
		return nil, false
	}

	trimmed := cloneMessages(messages)
	forceTrim := promptTokens > contextSize
	for forceTrim || a.contextManager.EstimateTokens(trimmed, tools) > targetTokens {
		start, end, ok := oldestDroppableActiveRange(trimmed)
		if !ok {
			return nil, false
		}
		next := make([]llm.Message, 0, len(trimmed)-(end-start))
		next = append(next, cloneMessages(trimmed[:start])...)
		next = append(next, cloneMessages(trimmed[end:])...)
		trimmed = next
		forceTrim = false
	}
	return trimmed, true
}

func oldestDroppableActiveRange(messages []llm.Message) (int, int, bool) {
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if i == 0 && msg.Role == llm.RoleUser {
			continue
		}
		if msg.Role == llm.RoleAssistant && len(msg.ToolCalls) > 0 {
			end := assistantToolChunkEnd(messages, i)
			if end > i {
				return i, end, true
			}
		}
		if msg.Role == llm.RoleAssistant || msg.Role == llm.RoleTool {
			return i, i + 1, true
		}
		if msg.Role == llm.RoleUser && i > 0 {
			end := i + 1
			for end < len(messages) && messages[end].Role != llm.RoleUser {
				end++
			}
			return i, end, true
		}
	}
	return 0, 0, false
}

func assistantToolChunkEnd(messages []llm.Message, assistantIndex int) int {
	if assistantIndex < 0 || assistantIndex >= len(messages) {
		return assistantIndex
	}
	pending := map[string]bool{}
	for _, tc := range messages[assistantIndex].ToolCalls {
		if tc.ID != "" {
			pending[tc.ID] = true
		}
	}
	end := assistantIndex + 1
	for end < len(messages) && messages[end].Role == llm.RoleTool {
		delete(pending, messages[end].ToolCallID)
		end++
		if len(pending) == 0 {
			break
		}
	}
	return end
}

func (a *AgentSession) PendingUserEvents() ([]*types.Event, error) {
	events, err := a.eventSessionStore.GetAllEvents(a.channelId)
	if err != nil {
		return nil, err
	}
	type candidate struct {
		event   *types.Event
		handled bool
	}
	var candidates []candidate
	byMessageID := map[string]int{}
	legacyCursor := 0
	for _, event := range events {
		switch event.EventType {
		case eventing.LogMessageUserCreated:
			message, decodeErr := eventing.DecodeLogMessage(event)
			if decodeErr != nil {
				continue
			}
			byMessageID[message.MessageID] = len(candidates)
			candidates = append(candidates, candidate{event: event})
		case eventing.LogMessageAgentCreated:
			message, decodeErr := eventing.DecodeLogMessage(event)
			if decodeErr != nil {
				continue
			}
			if message.InReplyTo != "" {
				if index, ok := byMessageID[message.InReplyTo]; ok && !candidates[index].handled {
					candidates[index].handled = true
				}
				continue
			}
			// Before in_reply_to was persisted, responses were associated with
			// the earliest unmatched user message. Match while walking the event
			// stream so an unthreaded notification can never consume a future user.
			for legacyCursor < len(candidates) && candidates[legacyCursor].handled {
				legacyCursor++
			}
			if legacyCursor < len(candidates) {
				candidates[legacyCursor].handled = true
				legacyCursor++
			}
		}
	}
	pending := make([]*types.Event, 0, len(candidates))
	for _, candidate := range candidates {
		if !candidate.handled {
			pending = append(pending, candidate.event)
		}
	}
	return pending, nil
}

// OnContextEvent registers a handler for events written to context.jsonpl.
func (a *AgentSession) OnContextEvent(eventType string, handler eventing.HandleFunc) error {
	return a.AgentLoop.OnContextEvent(eventType, handler)
}

// OnAuditEvent registers a handler for events written to events.jsonpl.
func (a *AgentSession) OnAuditEvent(eventType string, handler eventing.HandleFunc) error {
	return a.eventSessionStore.AddEventHandler(eventType, handler)
}

// OnEvent is kept as a compatibility wrapper for context events.
func (a *AgentSession) OnEvent(eventType string, handler eventing.HandleFunc) error {
	return a.OnContextEvent(eventType, handler)
}

func (a *AgentSession) AppendAuditEvent(e *types.Event) error {
	return a.eventSessionStore.Append(e)
}

// SetAssistantDeltaHandler installs a live, non-persistent assistant text
// callback. A clear event discards provisional text emitted for the current
// provider attempt. Persisted agent messages remain the source of truth.
func (a *AgentLoop) SetAssistantDeltaHandler(handler func(delta string, clear bool)) {
	a.assistantDeltaMu.Lock()
	a.assistantDeltaHandler = handler
	a.assistantDeltaMu.Unlock()
}

func (a *AgentLoop) publishAssistantDelta(delta string, clear bool) {
	a.assistantDeltaMu.RLock()
	handler := a.assistantDeltaHandler
	a.assistantDeltaMu.RUnlock()
	if handler != nil {
		handler(delta, clear)
	}
}

func (a *AgentSession) AuditEvents() ([]*types.Event, error) {
	return a.eventSessionStore.GetAllEvents(a.channelId)
}

func (a *AgentSession) PublishAuditEvent(e *types.Event) error {
	return a.eventSessionStore.PublishEvent(e)
}

// GetEvents returns all events from the event log (for testing/inspection).
func (a *AgentSession) GetEvents() ([]*types.Event, error) {
	return a.eventSessionStore.GetAllEvents(a.channelId)
}

// GetContextEvents returns all events from the context store (for testing/inspection).
func (a *AgentSession) GetContextEvents() ([]*types.Event, error) {
	return a.ContextEvents(a.channelId)
}

// RecordCommandOutcome publishes a command's visible result into the parent
// conversation. The key prevents a retry from publishing it twice.
func (a *AgentSession) RecordCommandOutcome(key, message string) (bool, error) {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(message) == "" {
		return false, fmt.Errorf("command outcome key and message are required")
	}
	events, err := a.GetContextEvents()
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if event.EventType != eventing.LLMAgentResponseCreated {
			continue
		}
		var payload eventing.LLMAgentResponse
		if json.Unmarshal([]byte(event.Payload), &payload) == nil && payload.CommandOutcomeKey == key {
			return false, nil
		}
	}
	content := strings.TrimSpace(message)
	event := eventing.NewLLMCommandOutcome(a.channelId, key, content)
	if _, err := a.contextSessionStore.AppendAgentResponse(event); err != nil {
		return false, err
	}
	a.appendActiveMessage(llm.Message{Role: llm.RoleAssistant, Content: content, Synthetic: true})
	return true, nil
}

func (a *AgentLoop) activeMessages() []llm.Message {
	a.llmMessagesMu.RLock()
	defer a.llmMessagesMu.RUnlock()
	return cloneMessages(a.llmMessages)
}

func (a *AgentLoop) setActiveMessages(messages []llm.Message) {
	a.llmMessagesMu.Lock()
	defer a.llmMessagesMu.Unlock()
	a.llmMessages = cloneMessages(messages)
}

func (a *AgentLoop) appendActiveMessage(message llm.Message) {
	a.llmMessagesMu.Lock()
	defer a.llmMessagesMu.Unlock()
	a.llmMessages = append(a.llmMessages, cloneMessages([]llm.Message{message})[0])
}

func (a *AgentLoop) currentProvider() llm.Provider {
	a.llmProviderMu.RLock()
	defer a.llmProviderMu.RUnlock()
	return a.llmProvider
}

func cloneMessages(messages []llm.Message) []llm.Message {
	out := make([]llm.Message, len(messages))
	for i, msg := range messages {
		out[i] = msg
		out[i].ToolCalls = append([]llm.ToolCall{}, msg.ToolCalls...)
		out[i].ResponsesReasoning = msg.ResponsesReasoning.Clone()
		if msg.Reasoning != nil {
			reasoning := *msg.Reasoning
			if reasoning.Text != nil {
				text := *reasoning.Text
				reasoning.Text = &text
			}
			if reasoning.Content != nil {
				content := *reasoning.Content
				reasoning.Content = &content
			}
			out[i].Reasoning = &reasoning
		}
	}
	return out
}

// GetContextMessages returns the active LLM messages (compacted view) for replay.
func (a *AgentLoop) GetContextMessages() []llm.Message {
	return a.activeMessages()
}

// ActiveMessageCount returns the number of messages in the active LLM context.
func (a *AgentLoop) ActiveMessageCount() int {
	return len(a.activeMessages())
}

// EstimatedContextTokens returns the estimated token count of the current active context window.
func (a *AgentLoop) EstimatedContextTokens() int {
	return a.contextManager.EstimateTokens(a.activeMessages(), a.llmToolDefinitions)
}

// ContextWindow returns the configured context window ceiling.
func (a *AgentLoop) ContextWindow() int {
	return a.contextManager.ContextWindow()
}

// ReservedTokens returns the configured reserved tokens.
func (a *AgentLoop) ReservedTokens() int {
	return a.contextManager.ReservedTokens()
}

func (a *AgentLoop) KeepRecentTokens() int {
	return a.contextManager.KeepRecentTokens()
}

func (a *AgentLoop) SummaryTokens() int {
	return a.contextManager.SummaryTokens()
}

func (a *AgentLoop) Model() string {
	provider := a.currentProvider()
	if provider == nil {
		return ""
	}
	return provider.GetModel()
}

// ReasoningEffort returns the current provider's reasoning effort, or "" when
// none is set or the provider does not support one.
func (a *AgentLoop) ReasoningEffort() string {
	reasoningProvider, ok := a.currentProvider().(llm.ReasoningProvider)
	if !ok {
		return ""
	}
	return strings.TrimSpace(reasoningProvider.ReasoningEffort())
}

func (a *AgentSession) AdapterType() string {
	return a.adapterType
}

func (a *AgentSession) ChannelID() string {
	return a.channelId
}

// CompactionCount returns how many times this session's context has been
// compacted, including compactions from before a resume. It returns 0 when
// the count cannot be read.
func (a *AgentSession) CompactionCount() int {
	if a.AgentLoop == nil || a.contextSessionStore == nil {
		return 0
	}
	count, err := a.contextSessionStore.CompactionCount(a.channelId)
	if err != nil {
		return 0
	}
	return count
}

// LLMSessionID is the opaque session ID providers such as OpenCode use for
// routing; model calls made outside the agent loop set it with
// llm.WithSessionID.
func (a *AgentSession) LLMSessionID() string {
	return a.llmSessionID()
}

func (a *AgentSession) llmSessionID() string {
	identity := a.adapterType + "\x00" + a.channelId
	return fmt.Sprintf("caretz_%x", sha256.Sum256([]byte(identity)))
}

func (a *AgentSession) BaseDir() string {
	return a.baseDir
}

// SessionDir is the directory containing this session's durable state.
// Incognito sessions have no durable directory.
func (a *AgentSession) SessionDir() string {
	if a == nil || a.inMemorySessionStore {
		return ""
	}
	return filepath.Join(a.baseDir, a.adapterType, a.channelId)
}

func (a *AgentSession) WorkspaceDir() string {
	return a.workspaceDir
}

// SetAgentsDirs records the subagents defined in dirs now. Only those can run
// in this session and its children, so an agent written during the session,
// for example by a Bash command, is ignored.
func (a *AgentSession) SetAgentsDirs(dirs []string) {
	a.agentsDirs = append([]string(nil), dirs...)
	if len(dirs) == 0 {
		dirs = []string{subagents.AgentsDir(a.WorkspaceDir())}
	}
	paths := subagents.Snapshot(dirs)
	a.agentsMu.Lock()
	a.agentPaths = paths
	a.agentsMu.Unlock()
	a.installSubagentControlTools()
}

func (a *AgentSession) inheritAgents(parent *AgentSession) {
	a.agentsDirs = parent.AgentsDirs()
	paths := parent.subagentPaths()
	a.agentsMu.Lock()
	a.agentPaths = paths
	a.agentsMu.Unlock()
}

// subagentPaths returns the subagents recorded when the session was created
// or its agent directories were set. The map is never modified.
func (a *AgentSession) subagentPaths() map[string]string {
	a.agentsMu.Lock()
	defer a.agentsMu.Unlock()
	return a.agentPaths
}

func (a *AgentSession) SetAllowedAgents(names map[string]bool) {
	if names == nil {
		a.allowedAgents = nil
		return
	}
	a.allowedAgents = make(map[string]bool, len(names))
	for name, allowed := range names {
		a.allowedAgents[name] = allowed
	}
}

func (a *AgentSession) AllowedAgents() map[string]bool {
	if a.allowedAgents == nil {
		return nil
	}
	out := make(map[string]bool, len(a.allowedAgents))
	for name, allowed := range a.allowedAgents {
		out[name] = allowed
	}
	return out
}

func (a *AgentSession) AgentsDirs() []string {
	return append([]string(nil), a.agentsDirs...)
}

func (a *AgentSession) SetSubagentModelResolver(resolver SubagentModelResolver) {
	a.subagentModelResolver = resolver
}

// resolveLocalImageModel resolves LocalImage's provider/model through the
// subagent resolver, so the same model rules decide where images may go.
func (a *AgentSession) resolveLocalImageModel(ctx context.Context, ref string) (tools.LocalImageModel, error) {
	resolution, err := a.subagentModelResolver.ResolveSubagentModel(ctx, SubagentModelRequest{
		Name:         "LocalImage",
		WorkspaceDir: a.WorkspaceDir(),
		Ref:          ref,
		ValidateOnly: true,
	})
	if err != nil {
		return tools.LocalImageModel{}, err
	}
	return tools.LocalImageModel{BaseURL: resolution.BaseURL, APIKey: resolution.APIKey, Model: resolution.Model}, nil
}

func (a *AgentLoop) ToolRegistry() *tools.Registry {
	a.toolRegistryMu.RLock()
	defer a.toolRegistryMu.RUnlock()
	return a.toolRegistry
}
