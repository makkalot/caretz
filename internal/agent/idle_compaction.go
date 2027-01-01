package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

type IdleCompactionPolicy struct {
	After        time.Duration
	TTL          time.Duration
	MinTokens    int
	DisableTools bool
}

type idleContextManager interface {
	IdleSummaryPrompt(string, int, string) (*types.Event, error)
	RebuildIdleContext(string) ([]llm.Message, error)
}

type idleCompactionState struct {
	mu             sync.Mutex
	workers        sync.WaitGroup
	timer          interface{ Stop() bool }
	generation     uint64
	pending        int
	finished       chan struct{}
	policy         IdleCompactionPolicy
	notice         func(string)
	restorePending bool // accessed under executionMu
	ctx            context.Context
	cancel         context.CancelFunc
	closed         bool
	now            func() time.Time
	afterFunc      func(time.Duration, func()) interface{ Stop() bool }
}

func (i *idleCompactionState) timeNow() time.Time {
	if i.now != nil {
		return i.now()
	}
	return time.Now()
}

func (a *AgentSession) EnableIdleCompaction(policy IdleCompactionPolicy, notice func(string)) {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	a.idle.invalidate()
	if !a.idle.closed && !a.childSession && !a.disableContextManager {
		if a.idle.ctx == nil {
			a.idle.ctx, a.idle.cancel = context.WithCancel(a.lifecycleCtx)
		}
		a.idle.policy = policy
		a.idle.notice = notice
	}
}

func (a *AgentSession) StopIdleCompaction() {
	i := &a.idle
	i.mu.Lock()
	i.closed = true
	i.invalidate()
	if i.cancel != nil {
		i.cancel()
	}
	i.mu.Unlock()
	i.workers.Wait()
}

func (a *AgentSession) SetIdleCompactionPolicy(policy IdleCompactionPolicy) {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	a.idle.invalidate()
	a.idle.policy = policy
}

func (a *AgentSession) IdleCompactionPolicy() IdleCompactionPolicy {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	return a.idle.policy
}

func (i *idleCompactionState) invalidate() {
	i.generation++
	if i.timer != nil && i.timer.Stop() {
		i.workers.Done()
	}
	i.timer = nil
}

func (a *AgentSession) IdleCompacting() bool {
	return a.IdleCompactionDone() != nil
}

// IdleCompactionDone observes an active compaction without disarming the timer.
func (a *AgentSession) IdleCompactionDone() <-chan struct{} {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	return a.idle.finished
}

// IdlePromptArriving gives a frontend that queues prompts before executing
// them an atomic choice between disarming the timer and joining a summary
// that has already started.
func (a *AgentSession) IdlePromptArriving() <-chan struct{} {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	if a.idle.pending == 0 && a.idle.finished == nil {
		a.idle.invalidate()
	}
	return a.idle.finished
}

// HoldIdleCompaction disarms the timer while a frontend command executes.
// If compaction already started, wait before allowing the command to mutate
// the session. Commands can then use the regular execution entry points.
func (a *AgentSession) HoldIdleCompaction(ctx context.Context) (func(), error) {
	release := a.enterIdleActivity()
	if !a.IdleCompacting() {
		return release, nil
	}
	if err := a.executionMu.LockContext(ctx); err != nil {
		release()
		return nil, err
	}
	a.executionMu.Unlock()
	return release, nil
}

func (a *AgentSession) enterIdleActivity() func() {
	i := &a.idle
	i.mu.Lock()
	i.invalidate()
	i.pending++
	i.mu.Unlock()
	return func() {
		i.mu.Lock()
		i.pending--
		i.mu.Unlock()
	}
}

func (a *AgentSession) idleRequestCapture(request *llm.CapturedRequest) (func(llm.CapturedRequest), uint64) {
	a.idle.mu.Lock()
	defer a.idle.mu.Unlock()
	if a.idle.closed || a.idle.notice == nil || a.idle.policy.After <= 0 {
		return nil, a.idle.generation
	}
	return func(captured llm.CapturedRequest) { *request = captured }, a.idle.generation
}

func (a *AgentSession) scheduleIdleCompaction(request llm.CapturedRequest, final llm.Message, requestGeneration uint64) {
	i := &a.idle
	i.mu.Lock()
	defer i.mu.Unlock()
	policy := i.policy
	if i.generation != requestGeneration || i.closed || i.notice == nil || i.pending > 1 || policy.After <= 0 || a.lifecycleCtx.Err() != nil ||
		(policy.TTL > 0 && policy.After >= policy.TTL) {
		return
	}
	before := a.contextManager.EstimateTokens(a.nextTurnHistory(), nil) - a.contextManager.EstimateTokens(nil, nil)
	if before < policy.MinTokens || !request.CanSummarize() {
		return
	}
	delay := max(0, policy.After-i.timeNow().Sub(request.Started))
	i.invalidate()
	generation := i.generation
	ctx := i.ctx
	i.workers.Add(1)
	run := func() {
		defer i.workers.Done()
		a.runIdleCompaction(ctx, generation, policy, request, final, before)
	}
	if i.afterFunc != nil {
		i.timer = i.afterFunc(delay, run)
	} else {
		i.timer = time.AfterFunc(delay, run)
	}
}

func (a *AgentSession) runIdleCompaction(ctx context.Context, generation uint64, policy IdleCompactionPolicy, request llm.CapturedRequest, final llm.Message, before int) {
	i := &a.idle
	if err := a.executionMu.LockContext(ctx); err != nil {
		return
	}
	i.mu.Lock()
	if i.generation != generation || ctx.Err() != nil || !idleCacheWarm(request.Started, i.timeNow(), policy.TTL) {
		i.mu.Unlock()
		a.executionMu.Unlock()
		return
	}
	i.timer = nil
	i.finished = make(chan struct{})
	notice := i.notice
	i.mu.Unlock()
	defer func() {
		i.mu.Lock()
		a.executionMu.Unlock()
		close(i.finished)
		i.finished = nil
		i.mu.Unlock()
	}()
	manager, ok := a.contextManager.(idleContextManager)
	if !ok {
		return
	}
	prompt, err := manager.IdleSummaryPrompt(a.channelId, before, a.renderedTaskState())
	if err == nil && prompt != nil {
		var instruction llm.Message
		instruction, err = eventing.EventToLLMMessage(prompt)
		prefixTokens := request.TokenEstimate + a.contextManager.EstimateTokens([]llm.Message{final}, nil) - a.contextManager.EstimateTokens(nil, nil)
		prefixTokens = max(prefixTokens, a.contextManager.EstimateTokens(a.activeMessages(), a.llmToolDefinitions))
		if err == nil && prefixTokens+a.contextManager.EstimateSummaryTokens(instruction.Content)+a.contextManager.SummaryTokens() <= a.contextManager.ContextWindow() {
			notice("Compacting context…")
			err = a.summarizeWhileIdle(ctx, policy, request, final, instruction.Content, prompt, before, notice)
		}
	}
	if err != nil && ctx.Err() == nil {
		a.logger.Warn("Idle compaction failed: %v", err)
		notice("Idle compaction failed. Continuing with the saved conversation.")
	}
}

func idleCacheWarm(started, now time.Time, ttl time.Duration) bool {
	if ttl <= 0 {
		return true
	}
	// Strip monotonic time so expiry also accounts for time spent asleep.
	elapsed := now.Round(0).Sub(started.Round(0))
	monotonic := now.Sub(started)
	return elapsed >= 0 && monotonic >= 0 && elapsed < ttl && monotonic < ttl && monotonic-elapsed <= time.Minute
}

func (a *AgentSession) reconcileIdleContext() error {
	if !a.idle.restorePending {
		return nil
	}
	manager := a.contextManager.(idleContextManager)
	messages, err := manager.RebuildIdleContext(a.channelId)
	if err != nil {
		return fmt.Errorf("restore context after idle compaction: %w", err)
	}
	a.setActiveMessages(messages)
	a.idle.restorePending = false
	return nil
}

func (a *AgentSession) summarizeWhileIdle(ctx context.Context, policy IdleCompactionPolicy, request llm.CapturedRequest, final llm.Message, instruction string, prompt *types.Event, before int, notice func(string)) error {
	if !idleCacheWarm(request.Started, a.idle.timeNow(), policy.TTL) {
		return nil
	}
	response, err := request.Summarize(ctx, final, instruction, policy.DisableTools, a.contextManager.SummaryTokens())
	if err != nil {
		return err
	}
	if strings.TrimSpace(response.Message.Content) == "" || len(response.Message.ToolCalls) != 0 {
		return fmt.Errorf("idle summary returned empty text or a tool call")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err = a.contextSessionStore.AppendUserMessage(prompt)
	if err == nil {
		summary := newSummaryResponseEventFromPrompt(a.channelId, "idle", 0, prompt, a.dateStampedSummary(&response))
		_, err = a.contextSessionStore.AppendAgentResponse(summary)
	}
	// An append may have persisted even when a subscriber returned an error.
	// Rebuild the active view from the durable history before releasing callers.
	a.idle.restorePending = true
	if restoreErr := a.reconcileIdleContext(); restoreErr != nil {
		return errors.Join(err, restoreErr)
	}
	if err != nil {
		return err
	}
	after := a.contextManager.EstimateTokens(a.nextTurnHistory(), nil) - a.contextManager.EstimateTokens(nil, nil)
	a.logger.Info("Idle compaction used %d cached input tokens", response.Usage.CachedPromptTokens)
	notice(fmt.Sprintf("Compacted while idle: %d → %d tokens. Disable with --no-idle-compaction.", before, after))
	return a.contextSessionStore.PublishEvent(eventing.NewCompactionCompleted(a.channelId, "idle", response.Message.Content, before, after))
}
