package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/types"
)

var (
	ErrWaiting     = errors.New("flow is waiting for an answer")
	ErrInterrupted = errors.New("flow was interrupted")
)

// EventStore reads a run's session log in append order.
type EventStore interface {
	Events(ctx context.Context, runID string) ([]*types.Event, error)
	Append(ctx context.Context, event *types.Event) error
}

// Run controls one run. Use one controller per run ID at a time.
type Run struct {
	id       string
	registry *Registry
	events   EventStore
	blobs    BlobStore
	agents   AgentRunner
	busy     atomic.Bool
}

func NewRun(id string, registry *Registry, events EventStore, blobs BlobStore, agents AgentRunner) *Run {
	return &Run{id: id, registry: registry, events: events, blobs: blobs, agents: agents}
}

type execution struct {
	run       *Run
	ctx       context.Context
	cancel    context.CancelFunc
	eachDepth atomic.Int64

	mu      sync.Mutex
	state   State
	keys    map[string]struct{}
	saveErr error
	waiting bool
}

func (r *Run) load(ctx context.Context) (State, error) {
	if r.id == "" || r.events == nil || r.registry == nil {
		return State{}, fmt.Errorf("flow run needs an ID, registry and event store")
	}
	events, err := r.events.Events(ctx, r.id)
	if err != nil {
		return State{}, fmt.Errorf("read flow run %s: %w", r.id, err)
	}
	return Replay(r.id, events, false)
}

func (r *Run) begin(ctx context.Context) (*execution, error) {
	if !r.busy.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("flow run %s is busy", r.id)
	}
	state, err := r.load(ctx)
	if err != nil {
		r.busy.Store(false)
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	return &execution{run: r, state: state, ctx: ctx, cancel: cancel, keys: make(map[string]struct{})}, nil
}

func (x *execution) close() {
	x.cancel()
	x.run.busy.Store(false)
}

func (x *execution) emit(event eventing.FlowEvent) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.saveErr != nil {
		return x.saveErr
	}
	if event.Type == eventing.FlowStepStarted {
		if err := x.ctx.Err(); err != nil {
			return err
		}
	}
	event.RunID, event.Revision = x.run.id, x.state.Revision+1
	envelope, err := eventing.NewFlowEvent(event)
	if err == nil {
		// Record terminal events even when the work context has been cancelled.
		err = x.run.events.Append(context.WithoutCancel(x.ctx), envelope)
	}
	if err != nil {
		x.saveErr = fmt.Errorf("save %s for flow %s: %w", event.Type, x.run.id, err)
		x.cancel()
		return x.saveErr
	}
	x.state.apply(event)
	return nil
}

// Start executes a new run. Its result is JSON, just as on replay.
func (r *Run) Start(ctx context.Context, name string, input any, autoApprove bool) (json.RawMessage, error) {
	data, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("encode flow input: %w", err)
	}
	return r.start(ctx, name, data, autoApprove)
}

func (r *Run) start(ctx context.Context, name string, input json.RawMessage, autoApprove bool) (json.RawMessage, error) {
	x, err := r.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer x.close()
	def, err := x.prepare(name, input, autoApprove)
	if err != nil {
		return nil, err
	}
	return x.execute(def, input)
}

// Prepare persists the input before a background executor accepts the run.
func (r *Run) Prepare(ctx context.Context, name string, input any, autoApprove bool) error {
	data, err := json.Marshal(input)
	if err != nil {
		return fmt.Errorf("encode flow input: %w", err)
	}
	x, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer x.close()
	_, err = x.prepare(name, data, autoApprove)
	return err
}

func (x *execution) prepare(name string, input json.RawMessage, autoApprove bool) (Definition, error) {
	r := x.run
	if x.state.Revision != 0 {
		return Definition{}, fmt.Errorf("flow run %s already exists", r.id)
	}
	def, ok := r.registry.Lookup(name)
	if !ok {
		return Definition{}, fmt.Errorf("unknown flow %q", name)
	}
	value, err := saveValue(x.ctx, r.blobs, input)
	if err != nil {
		return Definition{}, err
	}
	if err := x.emit(eventing.FlowEvent{Type: eventing.FlowRunStarted, Name: name, Input: value, AutoApprove: autoApprove}); err != nil {
		return Definition{}, err
	}
	return def, nil
}

// ExecutePrepared starts work on a newly prepared run.
func (r *Run) ExecutePrepared(ctx context.Context) (json.RawMessage, error) {
	return r.executeSaved(ctx, true)
}

func (r *Run) Resume(ctx context.Context) (json.RawMessage, error) {
	return r.executeSaved(ctx, false)
}

func (r *Run) executeSaved(ctx context.Context, prepared bool) (json.RawMessage, error) {
	// A run cancelled in the queue still records its terminal state.
	x, err := r.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer x.close()
	def, ok := r.registry.Lookup(x.state.Name)
	if !ok {
		return nil, fmt.Errorf("flow definition %q unavailable for run %s", x.state.Name, r.id)
	}
	if prepared && x.state.Revision != 1 {
		return nil, fmt.Errorf("flow run %s is no longer newly prepared", r.id)
	}
	if !prepared {
		if err := x.emit(eventing.FlowEvent{Type: eventing.FlowRunResumed}); err != nil {
			return nil, err
		}
	}
	var input json.RawMessage
	if ctx.Err() == nil {
		input, err = ReadValue(ctx, r.blobs, x.state.Input)
		if err != nil && ctx.Err() == nil {
			return x.end(nil, fmt.Errorf("restore flow input: %w", err))
		}
	}
	return x.execute(def, input)
}

func (x *execution) execute(def Definition, input json.RawMessage) (json.RawMessage, error) {
	var result any
	err := x.ctx.Err()
	if err == nil {
		result, err = def.Run(x.ctx, &Steps{execution: x}, input)
	}
	return x.end(result, err)
}

func (x *execution) end(result any, err error) (json.RawMessage, error) {
	if x.saveErr != nil {
		return nil, x.saveErr
	}
	end := eventing.FlowEvent{Type: eventing.FlowRunEnded, Status: eventing.FlowDone}
	var data json.RawMessage
	switch {
	case errors.Is(err, ErrInterrupted):
		end.Status = eventing.FlowInterrupted
	case x.ctx.Err() != nil:
		end.Status, err = eventing.FlowCancelled, x.ctx.Err()
	case x.waiting:
		end.Status, err = eventing.FlowWaiting, ErrWaiting
	case err == nil:
		data, err = json.Marshal(result)
		if err == nil {
			end.Output, err = saveValue(x.ctx, x.run.blobs, data)
		}
	}
	if errors.Is(context.Cause(x.ctx), ErrInterrupted) {
		end.Status, end.Output, err = eventing.FlowInterrupted, nil, context.Cause(x.ctx)
	} else if end.Status == eventing.FlowDone && x.ctx.Err() != nil {
		end.Status, end.Output, err = eventing.FlowCancelled, nil, x.ctx.Err()
	}
	if err != nil {
		if end.Status == eventing.FlowDone {
			end.Status = eventing.FlowFailed
		}
		end.Error = err.Error()
	}
	if saveErr := x.emit(end); saveErr != nil {
		return nil, saveErr
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Answer records a user answer. Resume can be called independently afterward.
func (r *Run) Answer(ctx context.Context, key, answer string) error {
	x, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer x.close()
	if x.state.Pending == nil || x.state.Pending.Key != key {
		return fmt.Errorf("flow run %s has no pending question %q", r.id, key)
	}
	return x.emit(eventing.FlowEvent{Type: eventing.FlowQuestionAnswered, Key: key, Answer: &eventing.FlowAnswer{Text: answer}})
}

// Reset invalidates a step or question. Subsequent steps still compare their own input.
func (r *Run) Reset(ctx context.Context, key string) error {
	x, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer x.close()
	_, step := x.state.Steps[key]
	_, question := x.state.questions[key]
	if !step && !question {
		return fmt.Errorf("flow run %s has no step or question %q", r.id, key)
	}
	return x.emit(eventing.FlowEvent{Type: eventing.FlowStepReset, Key: key})
}

// Restart executes the original input in a fresh run and leaves this log intact.
func (r *Run) Restart(ctx context.Context, fresh *Run, yes bool) (json.RawMessage, error) {
	if fresh == nil || fresh.id == r.id {
		return nil, fmt.Errorf("restart requires a new run ID")
	}
	s, err := r.load(ctx)
	if err != nil {
		return nil, err
	}
	input, err := ReadValue(ctx, r.blobs, s.Input)
	if err != nil {
		return nil, fmt.Errorf("restore input for restart: %w", err)
	}
	return fresh.start(ctx, s.Name, input, yes)
}
