package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/eventstore"
)

// CanHostFlowTools limits the integration to saved, top-level sessions.
func (a *AgentSession) CanHostFlowTools() bool {
	return !a.childSession && a.SessionDir() != ""
}

// BackgroundFlowRuns returns this session's flow IDs, oldest first.
func (a *AgentSession) BackgroundFlowRuns() ([]string, error) {
	runs, err := a.SubagentRuns()
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, run := range runs {
		if run.Flow {
			ids = append(ids, run.ChildSessionID)
		}
	}
	return ids, nil
}

func (a *AgentSession) activeFlow(id string) *asyncChild {
	a.asyncOwnedMu.Lock()
	defer a.asyncOwnedMu.Unlock()
	run := a.backgroundRuns[id]
	if run != nil && run.flow != nil {
		return run
	}
	return nil
}

func (a *AgentSession) flowActive(id string) bool { return a.activeFlow(id) != nil }

// InspectBackgroundFlow reads the run's audit log without opening a child session.
func (a *AgentSession) InspectBackgroundFlow(id string) (flow.State, error) {
	a.flowStartMu.Lock()
	defer a.flowStartMu.Unlock()
	return a.inspectBackgroundFlow(id)
}

func (a *AgentSession) inspectBackgroundFlow(id string) (flow.State, error) {
	if err := a.checkFlowOwner(id); err != nil {
		return flow.State{}, err
	}
	if active := a.activeFlow(id); active != nil {
		state, err := replayFlow(active.child, true)
		if err == nil {
			// A continuation may still be queued after the previous attempt ended.
			state.Status = eventing.FlowRunning
		}
		return state, err
	}
	root, err := a.openFlowRoot(id)
	if err != nil {
		return flow.State{}, err
	}
	defer func() { _ = root.Close() }()
	log, err := root.Open("events.jsonpl")
	if err != nil {
		return flow.State{}, fmt.Errorf("open flow %s log: %w", id, err)
	}
	defer func() { _ = log.Close() }()
	events, err := eventstore.ReadFileEvents(log, id)
	if err != nil {
		return flow.State{}, fmt.Errorf("read flow %s log: %w", id, err)
	}
	state, err := flow.Replay(id, events, false)
	if err == nil && state.Revision == 0 {
		return flow.State{}, fmt.Errorf("flow %s has no saved state", id)
	}
	return state, err
}

func (a *AgentSession) openFlowRoot(id string) (*os.Root, error) {
	parent := filepath.Dir(a.SessionDir())
	if err := checkFlowSessionPath(parent, id); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenRoot(id)
}

// ReadBackgroundFlowValue reads and verifies a value from a session-owned run.
func (a *AgentSession) ReadBackgroundFlowValue(ctx context.Context, id string, value *eventing.FlowValue) (json.RawMessage, error) {
	if err := a.checkFlowOwner(id); err != nil {
		return nil, err
	}
	return a.readBackgroundFlowValue(ctx, id, value)
}

func (a *AgentSession) readBackgroundFlowValue(ctx context.Context, id string, value *eventing.FlowValue) (json.RawMessage, error) {
	root, err := a.openFlowRoot(id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return flow.ReadValue(ctx, flow.DirectoryBlobs{Root: root}, value)
}

// ContinueBackgroundFlow applies a continuation to the revision the caller inspected.
// An answer or reset is saved before the worker is queued.
func (a *AgentSession) ContinueBackgroundFlow(ctx context.Context, registry *flow.Registry, state flow.State, answer *string, reset string) (string, error) {
	change := flowChange{revision: state.Revision, answer: answer, reset: reset}
	if state.Pending != nil {
		change.question = state.Pending.Key
	}
	if state.ID == "" || state.Revision == 0 {
		return "", fmt.Errorf("flow run state is required")
	}
	return a.launchFlow(ctx, registry, state.ID, "", nil, change, FlowOptions{})
}

// RestartBackgroundFlow queues a new run with the original input and no saved steps.
func (a *AgentSession) RestartBackgroundFlow(ctx context.Context, registry *flow.Registry, previous flow.State) (string, error) {
	a.flowStartMu.Lock()
	defer a.flowStartMu.Unlock()
	state, err := a.inspectBackgroundFlow(previous.ID)
	if err != nil {
		return "", err
	}
	if state.Status == eventing.FlowRunning || state.Revision != previous.Revision {
		return "", fmt.Errorf("flow %s is running or has changed; inspect it again", previous.ID)
	}
	input, err := a.readBackgroundFlowValue(ctx, state.ID, state.Input)
	if err != nil {
		return "", fmt.Errorf("read original flow input: %w", err)
	}
	return a.launchFlowLocked(ctx, registry, "", state.Name, input, flowChange{}, FlowOptions{})
}

// CancelBackgroundFlow uses the same cancellation path as background agents.
func (a *AgentSession) CancelBackgroundFlow(id string, fromModel bool) error {
	run := a.activeFlow(id)
	if run == nil {
		return fmt.Errorf("flow %s is not running", id)
	}
	reason := eventing.SubagentStopUserCancelled
	if fromModel {
		reason = eventing.SubagentStopModelCancelled
	}
	run.requestCancel(subagentCancel{reason: reason})
	return nil
}
