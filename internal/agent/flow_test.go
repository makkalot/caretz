package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

func testFlowRegistry(t *testing.T, fn flow.Func) *flow.Registry {
	t.Helper()
	r := &flow.Registry{}
	if err := r.Register(flow.Definition{Name: "test-flow", Run: fn}); err != nil {
		t.Fatal(err)
	}
	return r
}

func waitFlows(t *testing.T, session *AgentSession) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := session.WaitForBackgroundSubagents(ctx); err != nil {
		t.Fatal(err)
	}
}

func awaitErr(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background flow test")
	}
}

func savedFlowState(t *testing.T, parent *AgentSession, id string) flow.State {
	t.Helper()
	child, err := parent.NewChildSessionWithOptions(ChildSessionOptions{ResumeChannelID: id})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := child.Close(); err != nil {
			t.Error(err)
		}
	}()
	state, err := replayFlow(child, false)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

type flowTestProvider struct {
	subagentModelTestProvider
	chat func(context.Context, string, string, []llm.ToolDefinition) (llm.Response, error)
}

func (p *flowTestProvider) ChatContext(ctx context.Context, system string, messages []llm.Message, defs []llm.ToolDefinition, _ func(string)) (llm.Response, error) {
	return p.chat(ctx, system, messages[len(messages)-1].Content, defs)
}

func TestBackgroundFlowChatAndExactlyOneReport(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	goStep, releaseStep := make(chan struct{}), make(chan struct{})
	foreground, releaseForeground := make(chan struct{}), make(chan struct{})
	var parentCalls atomic.Int32
	var reports atomic.Int32
	parent := &flowTestProvider{chat: func(ctx context.Context, system, prompt string, _ []llm.ToolDefinition) (llm.Response, error) {
		parentCalls.Add(1)
		if strings.Contains(prompt, "foreground request") {
			if strings.Contains(system, "Active background flows:") || strings.Contains(system, "1 running") {
				t.Errorf("flow progress changed the system prompt: %s", system)
			}
			if strings.Count(prompt, "· 0/1 steps, 1 running ·") != 1 || StripFlowNotice(StripDateStamp(prompt)) != "foreground request" {
				t.Errorf("foreground user message lacks one removable flow line: %s", prompt)
			}
			close(foreground)
			select {
			case <-releaseForeground:
			case <-ctx.Done():
				return llm.Response{}, ctx.Err()
			}
		}
		if strings.Contains(prompt, "result from child") {
			if strings.Contains(prompt, "<caretz-flow-status>") {
				t.Errorf("flow report has a progress notice: %s", prompt)
			}
			reports.Add(1)
		}
		return asyncTestResponse("parent reply"), nil
	}}
	stepCalled := make(chan struct{})
	var attempts atomic.Int32
	model := &flowTestProvider{chat: func(_ context.Context, system, _ string, defs []llm.ToolDefinition) (llm.Response, error) {
		var names []string
		for _, tool := range defs {
			names = append(names, tool.Name)
		}
		if !strings.Contains(system, "role system prompt") || !slices.Equal(names, []string{"Read"}) {
			t.Errorf("step model got prompt %q and tools %v", system, names)
		}
		if attempts.Add(1) == 1 {
			close(stepCalled)
			return llm.Response{Content: "Try again", Usage: llm.Usage{TotalTokens: 7}}, nil
		}
		return llm.Response{Content: `{"text":"result from child"}`, Usage: llm.Usage{TotalTokens: 11}}, nil
	}}
	reg := (&tools.Registry{}).WithDisabledTools(map[string]bool{"Write": true})
	session := newBackgroundSessionWithRegistry(t, parent, model, nil, reg)
	registry := testFlowRegistry(t, func(ctx context.Context, s *flow.Steps, _ json.RawMessage) (any, error) {
		if _, err := flow.Do(s, "first", "", func(ctx context.Context, _ string) (string, error) {
			close(goStep)
			select {
			case <-releaseStep:
				return "first", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}); err != nil {
			return nil, err
		}
		return flow.Agent[string, json.RawMessage](s, "role", flow.Role{
			Prompt: "role system prompt", Model: "child", AllowedTools: []string{"Read", "Write", "CallSubagent", tools.AskUserToolName},
		}, "step data", nil)
	})
	id, err := session.StartBackgroundFlow(ctx, registry, "test-flow", nil, FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	awaitAsyncSignal(t, goStep)
	if parentCalls.Load() != 0 {
		t.Fatal("a step event started a main-session model turn")
	}
	turn := make(chan error, 1)
	go func() {
		_, err := session.Call(ctx, "foreground request")
		turn <- err
	}()
	awaitAsyncSignal(t, foreground)
	close(releaseStep)
	awaitAsyncSignal(t, stepCalled)
	if parentCalls.Load() != 1 {
		t.Fatal("flow step interrupted the foreground")
	}
	close(releaseForeground)
	awaitErr(t, turn)
	waitFlows(t, session)
	if parentCalls.Load() != 2 || reports.Load() != 1 {
		t.Fatalf("main calls = %d, report calls = %d", parentCalls.Load(), reports.Load())
	}
	state := savedFlowState(t, session, id)
	step := state.Steps["role"]
	if state.Status != eventing.FlowDone || state.TotalTokens != 18 || !strings.HasPrefix(step.ChildSessionID, id+"-step-") {
		t.Fatalf("run status = %s, tokens = %d, step child = %s", state.Status, state.TotalTokens, step.ChildSessionID)
	}
}

func TestFlowStepsFollowSubagentToolPolicy(t *testing.T) {
	parent := newRecordingParent()
	var calls atomic.Int32
	model := &flowTestProvider{chat: func(_ context.Context, _, _ string, defs []llm.ToolDefinition) (llm.Response, error) {
		calls.Add(1)
		var got []string
		for _, tool := range defs {
			got = append(got, tool.Name)
		}
		if !slices.Equal(got, []string{"Read"}) {
			t.Errorf("flow step tools = %v, want only Read", got)
		}
		return asyncTestResponse(`{"ok":true}`), nil
	}}
	reg := (&tools.Registry{}).WithSubagentTools(tools.SubagentTools{DisabledTools: map[string]bool{"Bash": true}})
	session := newBackgroundSessionWithRegistry(t, parent, model, nil, reg)
	if !session.ToolRegistry().IsToolEnabled("Bash") {
		t.Fatal("test requires Bash to be enabled in the main session")
	}
	registry := testFlowRegistry(t, func(_ context.Context, s *flow.Steps, _ json.RawMessage) (any, error) {
		role := flow.Role{Model: "child", AllowedTools: []string{"Read", "Bash"}}
		return flow.Agent[string, json.RawMessage](s, "role", role, "input", nil)
	})
	id, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", nil, FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFlows(t, session)
	if status := savedFlowState(t, session, id).Status; calls.Load() != 1 || status != eventing.FlowDone {
		t.Fatalf("flow model calls = %d, status = %s", calls.Load(), status)
	}
}

func TestWaitingFlowFreesSlotAndCanBeAnswered(t *testing.T) {
	parent := newRecordingParent()
	session := newBackgroundSession(t, parent, parent, nil)
	// Leave exactly one shared executor slot for both flows.
	for range cap(asyncRunCapacity) - 1 {
		asyncRunCapacity <- struct{}{}
	}
	defer func() {
		for range cap(asyncRunCapacity) - 1 {
			<-asyncRunCapacity
		}
	}()
	second := make(chan struct{})
	first := make(chan struct{})
	ask := make(chan struct{})
	registry := testFlowRegistry(t, func(_ context.Context, s *flow.Steps, input json.RawMessage) (any, error) {
		if string(input) == `"second"` {
			close(second)
			return "second result", nil
		}
		if _, err := flow.Do(s, "draft", "", func(ctx context.Context, _ string) (string, error) {
			close(first)
			select {
			case <-ask:
				return "draft", nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}); err != nil {
			return nil, err
		}
		return flow.Human(s, "approve", eventing.FlowQuestion{Prompt: "Approve this draft?"})
	})
	id, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", "first", FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	awaitAsyncSignal(t, first)
	session.executionMu.Lock()
	unlock := sync.OnceFunc(session.executionMu.Unlock)
	defer unlock()
	if _, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", "second", FlowOptions{}); err != nil {
		close(ask)
		t.Fatal(err)
	}
	close(ask)
	awaitAsyncSignal(t, second)
	unlock()
	waitFlows(t, session)
	state := savedFlowState(t, session, id)
	if state.Status != eventing.FlowWaiting || state.Pending == nil {
		t.Fatalf("waiting state = %+v", state)
	}
	if _, err := session.ResumeBackgroundFlow(t.Context(), registry, id, 0); err == nil {
		t.Fatal("an unanswered question relaunched the flow")
	}
	if got, err := session.AnswerBackgroundFlow(t.Context(), registry, id, "approve", "approved result", 0); err != nil || got != id {
		t.Fatalf("answer = %q, %v", got, err)
	}
	waitFlows(t, session)
	questions, results := 0, 0
	for _, call := range parent.calls() {
		if strings.Contains(call, "Approve this draft?") {
			questions++
		}
		if strings.Contains(call, "approved result") {
			results++
		}
	}
	if questions != 1 || results != 1 || savedFlowState(t, session, id).Status != eventing.FlowDone {
		t.Fatalf("question turns = %d, result turns = %d, calls = %q", questions, results, parent.calls())
	}
}

func TestBackgroundFlowStopCauses(t *testing.T) {
	for _, mode := range []string{"close", "timeout", "user cancel"} {
		t.Run(mode, func(t *testing.T) {
			parent := newRecordingParent()
			session := newBackgroundSession(t, parent, parent, nil)
			entered := make(chan struct{})
			var attempts atomic.Int32
			registry := testFlowRegistry(t, func(_ context.Context, s *flow.Steps, _ json.RawMessage) (any, error) {
				return flow.Do(s, "blocked", 0, func(ctx context.Context, _ int) (string, error) {
					if attempts.Add(1) > 1 {
						return "resumed", nil
					}
					close(entered)
					<-ctx.Done()
					return "", ctx.Err()
				})
			})
			opts := FlowOptions{}
			if mode == "timeout" {
				opts.Timeout = 50 * time.Millisecond
			}
			id, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", nil, opts)
			if err != nil {
				t.Fatal(err)
			}
			want := eventing.FlowInterrupted
			wantError := flow.ErrInterrupted.Error()
			switch mode {
			case "close":
				awaitAsyncSignal(t, entered)
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
				session, err = NewAgentSession(session.adapterType, session.channelId, SessionParams{
					BaseDir: session.baseDir, WorkspaceDir: session.workspaceDir, Provider: parent,
				})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = session.Close() })
			case "user cancel":
				awaitAsyncSignal(t, entered)
				if _, err := session.CancelBackgroundSubagentForUser(id); err != nil {
					t.Fatal(err)
				}
				want = eventing.FlowCancelled
				wantError = context.Canceled.Error()
			case "timeout":
				wantError = "flow timed out after 50ms: " + flow.ErrInterrupted.Error()
			}
			waitFlows(t, session)
			if state := savedFlowState(t, session, id); state.Status != want || state.Error != wantError {
				t.Fatalf("status = %s, error = %q, want %s, %q", state.Status, state.Error, want, wantError)
			}
			if mode == "timeout" {
				if calls := parent.calls(); len(calls) != 1 || !strings.Contains(calls[0], wantError) {
					t.Fatalf("timeout report = %q", calls)
				}
			}
			if mode == "close" {
				if _, err := session.ResumeBackgroundFlow(t.Context(), registry, id, 0); err != nil {
					t.Fatal(err)
				}
				waitFlows(t, session)
				if state := savedFlowState(t, session, id); state.Status != eventing.FlowDone || attempts.Load() != 2 {
					t.Fatalf("resumed status = %s, attempts = %d", state.Status, attempts.Load())
				}
			}
		})
	}
}

func TestBackgroundFlowTruncatesReportAndSavesFullText(t *testing.T) {
	parent := newRecordingParent()
	session := newBackgroundSession(t, parent, parent, nil)
	full := strings.Repeat("ø", flowReportLimit)
	registry := testFlowRegistry(t, func(context.Context, *flow.Steps, json.RawMessage) (any, error) {
		return full, nil
	})
	id, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", nil, FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	waitFlows(t, session)
	calls := parent.calls()
	path := filepath.Join(filepath.Dir(session.SessionDir()), id, "flow-result.txt")
	if len(calls) != 1 || !utf8.ValidString(calls[0]) || !strings.Contains(calls[0], path) {
		t.Fatalf("expected one UTF-8 result with the path %s, got %d calls", path, len(calls))
	}
	events, err := session.AuditEvents()
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.EventType == eventing.LogMessageUserCreated {
			msg, err := eventing.DecodeLogMessage(event)
			if err != nil || len(msg.Content) > flowReportLimit {
				t.Fatalf("report is %d bytes: %v", len(msg.Content), err)
			}
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != full {
		t.Fatalf("full report: %d bytes, %v", len(data), err)
	}
}

func TestClosingSessionInterruptsQueuedFlowWithoutRunningIt(t *testing.T) {
	for range cap(asyncRunCapacity) {
		asyncRunCapacity <- struct{}{}
	}
	defer func() {
		for range cap(asyncRunCapacity) {
			<-asyncRunCapacity
		}
	}()
	parent := newRecordingParent()
	session := newBackgroundSession(t, parent, parent, nil)
	registry := testFlowRegistry(t, func(context.Context, *flow.Steps, json.RawMessage) (any, error) {
		t.Error("queued flow ran after its parent closed")
		return nil, nil
	})
	id, err := session.StartBackgroundFlow(t.Context(), registry, "test-flow", nil, FlowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	state := savedFlowState(t, session, id)
	if state.Status != eventing.FlowInterrupted || state.Error != flow.ErrInterrupted.Error() || len(parent.calls()) != 0 {
		t.Fatalf("queued run ended as %s (%s), parent calls %q", state.Status, state.Error, parent.calls())
	}
}

func TestBackgroundFlowProgressCoalescesBetweenTicks(t *testing.T) {
	parent := newRecordingParent()
	session := newBackgroundSession(t, parent, parent, nil)
	child, err := session.newChildSession(ChildSessionOptions{}, session.channelId+"-flow-9af10000-0000-4000-8000-000000000000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Close() })
	run := &asyncChild{child: child}
	var revision uint64
	appendEvent := func(e eventing.FlowEvent) {
		t.Helper()
		revision++
		e.RunID, e.Revision = child.channelId, revision
		event, err := eventing.NewFlowEvent(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := child.AppendAuditEvent(event); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var updates []string
	if err := session.OnAuditEvent(eventing.StatusUpdated, func(e *types.Event) error {
		var status eventing.Status
		if err := json.Unmarshal([]byte(e.Payload), &status); err != nil {
			return err
		}
		mu.Lock()
		updates = append(updates, status.Message)
		mu.Unlock()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	appendEvent(eventing.FlowEvent{Type: eventing.FlowRunStarted, Name: "test-flow"})
	appendEvent(eventing.FlowEvent{Type: eventing.FlowStepStarted, Key: "first"})
	ticks := make(chan time.Time)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		session.publishFlowProgress(ctx, run, ticks)
		done <- nil
	}()
	tick := func() {
		t.Helper()
		select {
		case ticks <- time.Now():
		case <-time.After(5 * time.Second):
			t.Fatal("progress watcher missed tick")
		}
	}
	tick()
	tick() // A duplicate snapshot produces no extra status.
	tick()
	appendEvent(eventing.FlowEvent{Type: eventing.FlowStepCompleted, Key: "first", Usage: &llm.Usage{TotalTokens: 41000}})
	appendEvent(eventing.FlowEvent{Type: eventing.FlowStepStarted, Key: "second"})
	tick()
	close(ticks)
	awaitErr(t, done)
	mu.Lock()
	defer mu.Unlock()
	if len(updates) != 2 || !strings.Contains(updates[0], "test-flow 9af1 · running · 0/1 steps, 1 running") ||
		!strings.Contains(updates[1], "1/2 steps, 1 running · 41k tokens") {
		t.Fatalf("status updates = %q", updates)
	}
	if len(parent.calls()) != 0 {
		t.Fatalf("progress triggered a model turn: %q", parent.calls())
	}
}
