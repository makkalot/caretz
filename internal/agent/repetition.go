package agent

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/makkalot/caretz/lib/llm"
)

const (
	LoopGuardRepetitionEvent = "LoopGuard.Repetition"
	repetitionNote           = "[caretz] Your last reply was cut off because it kept repeating itself. Don't restart the analysis. Pick the next step and do it now."
	maxRepetitionRecoveries  = 3
)

type repetitionRecord struct {
	Turn       uint64     `json:"turnVersion"`
	Step       int        `json:"step"`
	Attempt    int        `json:"attempt"`
	Stream     string     `json:"stream"`
	DetectedBy string     `json:"detectedBy"`
	Action     string     `json:"action"`
	Recovered  bool       `json:"recovered,omitempty"`
	Usage      *llm.Usage `json:"usage,omitempty"`
	Estimated  bool       `json:"estimated,omitempty"`
}

type repetitionRecovery struct {
	hooks                *loopGuardHooks
	turn                 uint64
	thinkingOffSupported bool
	retries              int
	last                 repetitionRecord
}

func (a *AgentLoop) repetitionRecovery(provider llm.Provider, turn uint64) repetitionRecovery {
	recovery := repetitionRecovery{turn: turn}
	hooks := a.loopGuardHooks()
	if hooks == nil {
		return recovery
	}
	local, ok := provider.(interface{ IsLocalModel() bool })
	if hooks.cfg.Repetition.Enabled(ok && local.IsLocalModel()) {
		recovery.hooks = hooks
		thinking, ok := provider.(interface{ SupportsThinkingOff() bool })
		recovery.thinkingOffSupported = ok && thinking.SupportsThinkingOff()
	}
	return recovery
}

func (r *repetitionRecovery) request(ctx context.Context, messages []llm.Message) (context.Context, []llm.Message) {
	if r.hooks == nil {
		return ctx, messages
	}
	cfg := r.hooks.cfg.Repetition
	ctx = llm.WithRepetitionGuard(ctx, llm.RepetitionSettings{Reasoning: cfg.Reasoning, Answer: cfg.Answer})
	if r.last.Attempt == 0 {
		return ctx, messages
	}
	if r.last.Action == "thinking_off" {
		ctx = llm.WithThinkingOff(ctx)
	}
	messages = slices.Clone(messages)
	messages[len(messages)-1].Content += "\n\n" + repetitionNote
	return ctx, messages
}

func (r *repetitionRecovery) cut(err error, step int) (tokens int64, retry bool) {
	var loop *llm.RepetitionError
	if r.hooks == nil || !errors.As(err, &loop) {
		return 0, false
	}
	attempt := r.last.Attempt + 1
	if r.last.Attempt > 0 {
		step = r.last.Step
	}
	record := repetitionRecord{
		Turn: r.turn, Step: step, Attempt: attempt,
		Stream: loop.Stream, DetectedBy: loop.DetectedBy, Usage: &loop.Usage, Estimated: loop.Estimated,
	}
	var status string
	switch {
	case r.retries >= maxRepetitionRecoveries:
		record.Action, status = "end_turn", "ending the turn after reaching the retry limit"
	case attempt == 1:
		record.Action, status = "note", "retrying with a recovery note"
	case attempt == 2 && r.thinkingOffSupported:
		record.Action, status = "thinking_off", "retrying with thinking off"
	default:
		record.Action, status = "end_turn", "ending the turn"
	}
	r.last = record
	r.hooks.recordRepetition(record)
	r.hooks.notify(fmt.Sprintf("repetition detected (%s), %s", loop.Stream, status))
	if record.Action == "end_turn" {
		return loop.Usage.TotalTokens, false
	}
	r.retries++
	return loop.Usage.TotalTokens, true
}

func (r *repetitionRecovery) recovered() {
	if r.last.Attempt == 0 {
		return
	}
	record := r.last
	record.Usage = nil
	record.Estimated = false
	record.Recovered = true
	r.hooks.recordRepetition(record)
	r.last = repetitionRecord{}
}
