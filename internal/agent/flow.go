package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/makkalot/caretz/internal/flow"
	"github.com/makkalot/caretz/internal/subagents"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/internal/uuid"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/types"
)

const (
	defaultFlowTimeout   = time.Hour
	flowProgressInterval = 2 * time.Second
	flowReportLimit      = 16 * 1024
	flowReportSuffix     = "\n\nReport this outcome to the user. If it asks a question, relay the question and wait for the user to answer."
)

type FlowOptions struct {
	Timeout     time.Duration
	AutoApprove bool
}

type flowChange struct {
	question, reset string
	answer          *string
	revision        uint64
}

type backgroundFlow struct {
	run      *flow.Run
	blobs    flow.DirectoryBlobs
	prepared bool
}

type flowEventStore struct{ session *AgentSession }

func (s flowEventStore) Events(_ context.Context, _ string) ([]*types.Event, error) {
	return s.session.AuditEvents()
}

func (s flowEventStore) Append(_ context.Context, event *types.Event) error {
	return s.session.AppendAuditEvent(event)
}

// StartBackgroundFlow accepts a registered flow on behalf of the caller.
// Callers that expose this to a model must enforce the definition's start policy.
func (a *AgentSession) StartBackgroundFlow(ctx context.Context, registry *flow.Registry, name string, input any, opts FlowOptions) (string, error) {
	return a.launchFlow(ctx, registry, "", name, input, flowChange{}, opts)
}

// ResumeBackgroundFlow resumes a stopped run in its original session.
func (a *AgentSession) ResumeBackgroundFlow(ctx context.Context, registry *flow.Registry, id string, timeout time.Duration) (string, error) {
	if id == "" {
		return "", fmt.Errorf("flow run ID is required")
	}
	return a.launchFlow(ctx, registry, id, "", nil, flowChange{}, FlowOptions{Timeout: timeout})
}

// AnswerBackgroundFlow records a user's answer and queues another execution.
// An empty key selects the pending question.
func (a *AgentSession) AnswerBackgroundFlow(ctx context.Context, registry *flow.Registry, id, key, answer string, timeout time.Duration) (string, error) {
	if id == "" {
		return "", fmt.Errorf("flow run ID is required")
	}
	return a.launchFlow(ctx, registry, id, "", nil, flowChange{question: key, answer: &answer}, FlowOptions{Timeout: timeout})
}

func (a *AgentSession) launchFlow(ctx context.Context, registry *flow.Registry, id, name string, input any, change flowChange, opts FlowOptions) (string, error) {
	a.flowStartMu.Lock()
	defer a.flowStartMu.Unlock()
	return a.launchFlowLocked(ctx, registry, id, name, input, change, opts)
}

func (a *AgentSession) launchFlowLocked(ctx context.Context, registry *flow.Registry, id, name string, input any, change flowChange, opts FlowOptions) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := a.lifecycleCtx.Err(); err != nil {
		return "", err
	}
	if a.SessionDir() == "" {
		return "", fmt.Errorf("background flows require a saved session")
	}
	if registry == nil {
		return "", fmt.Errorf("flow registry is required")
	}
	if id == "" {
		def, ok := registry.Lookup(name)
		if !ok {
			return "", fmt.Errorf("unknown flow %q", name)
		}
		if def.CheckStart != nil {
			if err := def.CheckStart(); err != nil {
				return "", err
			}
		}
	} else {
		if err := a.checkFlowOwner(id); err != nil {
			return "", err
		}
		if a.flowActive(id) {
			return "", fmt.Errorf("flow %s is already running", id)
		}
		if err := checkFlowSessionPath(filepath.Dir(a.SessionDir()), id); err != nil {
			return "", err
		}
	}
	registryTools := a.backgroundToolRegistry()
	var freshID string
	if id == "" {
		freshID = a.channelId + "-flow-" + uuid.NewV4().String()
	}
	child, err := a.newChildSession(ChildSessionOptions{
		ResumeChannelID: id, SystemPrompt: "Background flow session.",
		ToolRegistry:      registryTools,
		IsolatedExecution: true, NonInteractivePermissions: true,
	}, freshID)
	if err != nil {
		return "", fmt.Errorf("open flow session: %w", err)
	}
	run, err := a.prepareFlow(ctx, child, registry, name, input, change, opts)
	if err != nil {
		return "", errors.Join(err, child.Close())
	}
	request := eventing.AsyncRunRequest{
		RequestID: uuid.NewV4().String(), Source: eventing.AsyncRunFlow, SourceID: child.ChannelID(),
		Prompt: run.definition.Name, Mode: eventing.AsyncRunFlow, Timeout: opts.Timeout,
	}
	if err := a.AppendAuditEvent(eventing.NewBackgroundFlowInvocation(a.channelId, child.channelId, run.definition.Name, eventing.FlowRunning, "")); err != nil {
		return "", errors.Join(err, run.flow.blobs.Root.Close(), child.Close())
	}
	a.registerPreparedAsyncChild(request.RequestID, run)
	if err := a.PublishAsyncEvent(ctx, eventing.NewAsyncRunRequested(a.channelId, request)); err != nil {
		if prepared := a.takePreparedAsyncChild(request.RequestID); prepared != nil {
			cancelled, cancel := context.WithCancel(context.WithoutCancel(ctx))
			cancel()
			a.abandonAsyncChild(prepared, cancelled, err)
			return "", err
		}
	}
	return child.ChannelID(), nil
}

func (a *AgentSession) prepareFlow(ctx context.Context, child *AgentSession, registry *flow.Registry, name string, input any, change flowChange, opts FlowOptions) (*asyncChild, error) {
	root, err := os.OpenRoot(child.SessionDir())
	if err != nil {
		return nil, fmt.Errorf("open flow session folder: %w", err)
	}
	blobs := flow.DirectoryBlobs{Root: root}
	state, err := replayFlow(child, false)
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	if change.revision != 0 && state.Revision != change.revision {
		return nil, errors.Join(fmt.Errorf("flow %s changed; inspect it again", child.channelId), root.Close())
	}
	prepared := name != ""
	if !prepared {
		name = state.Name
	}
	def, ok := registry.Lookup(name)
	if !ok {
		return nil, errors.Join(fmt.Errorf("unknown flow %q", name), root.Close())
	}
	if def.EditsFiles && child.ToolRegistry().WorkspaceReadOnly() {
		return nil, errors.Join(fmt.Errorf("flow %q requires a writable workspace", name), root.Close())
	}
	runner := flowAgentRunner{session: child, readOnly: !def.EditsFiles}
	run := flow.NewRun(child.channelId, registry, flowEventStore{child}, blobs, runner)
	switch {
	case prepared:
		err = run.Prepare(ctx, name, input, opts.AutoApprove)
	case change.answer != nil:
		key := change.question
		if key == "" && state.Pending != nil {
			key = state.Pending.Key
		}
		err = run.Answer(ctx, key, *change.answer)
	case change.reset != "":
		err = run.Reset(ctx, change.reset)
	case state.Status == eventing.FlowDone:
		err = fmt.Errorf("flow %s already finished", child.channelId)
	case state.Status == eventing.FlowWaiting && state.Pending != nil:
		err = fmt.Errorf("flow %s is waiting for an answer to %q", child.channelId, state.Pending.Key)
	}
	if err != nil {
		return nil, errors.Join(err, root.Close())
	}
	return &asyncChild{child: child, definition: subagents.Definition{Name: name},
		flow: &backgroundFlow{run: run, blobs: blobs, prepared: prepared}}, nil
}

func (a *AgentSession) checkFlowOwner(id string) error {
	suffix, ok := strings.CutPrefix(id, a.channelId+"-flow-")
	_, legacyErr := strconv.ParseUint(suffix, 10, 64)
	if !ok || (!isFlowUUID(suffix) && legacyErr != nil) {
		return fmt.Errorf("flow %q does not belong to this session", id)
	}
	runs, err := a.SubagentRuns()
	if err != nil {
		return err
	}
	for _, run := range runs {
		if run.ChildSessionID == id && run.Flow {
			return nil
		}
	}
	return fmt.Errorf("flow %q does not belong to this session", id)
}

func isFlowUUID(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id.String() == s
}

func checkFlowSessionPath(parent, id string) error {
	root, err := os.OpenRoot(parent)
	if err != nil {
		return fmt.Errorf("open parent session folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(id)
	if err != nil {
		return fmt.Errorf("inspect flow folder: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("flow %q does not have a session directory", id)
	}
	for _, file := range []string{"events.jsonpl", "context.jsonpl"} {
		info, err := root.Lstat(filepath.Join(id, file))
		if err != nil {
			return fmt.Errorf("inspect flow session log %s: %w", file, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("flow session log %s is not a regular file", file)
		}
	}
	return nil
}

func (a *AgentSession) runBackgroundFlow(ctx context.Context, run *asyncChild, request eventing.AsyncRunRequest) (status, errorText string) {
	var report string
	defer func() {
		if recovered := recover(); recovered != nil {
			status, errorText = "panicked", fmt.Sprint(recovered)
			state := flow.State{Status: eventing.FlowInterrupted, Error: errorText}
			_, report = flowOutcome(run, state, nil)
			a.recordFlowInvocation(run, state.Status, state.Error)
		}
		if err := errors.Join(run.flow.blobs.Root.Close(), run.child.Close()); err != nil {
			a.logger.Warn("Close flow %s: %v", run.child.channelId, err)
		}
		finishOwnedWork(ctx)
		a.finishBackgroundRunWithReport(run, report)
	}()

	timeout := request.Timeout
	if timeout <= 0 {
		timeout = defaultFlowTimeout
	}
	releaseSlot := func() {}
	select {
	case asyncRunCapacity <- struct{}{}:
		releaseSlot = sync.OnceFunc(func() { <-asyncRunCapacity })
		defer releaseSlot()
		var cancel context.CancelFunc
		cause := fmt.Errorf("flow timed out after %s: %w", timeout, flow.ErrInterrupted)
		ctx, cancel = context.WithTimeoutCause(ctx, timeout, cause)
		defer cancel()
		if request.RequestID != "" && ctx.Err() == nil {
			if err := a.PublishAsyncEvent(ctx, eventing.NewAsyncRunStarted(a.channelId, request)); err != nil && ctx.Err() == nil {
				a.logger.Warn("Publish flow %s start: %v", run.child.channelId, err)
			}
		}
	case <-ctx.Done():
	}
	stopProgress := a.watchFlowProgress(ctx, run)
	defer stopProgress()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	ctx = context.WithValue(ctx, backgroundWebKey{}, backgroundWebSession{owner: a, run: run.child, stop: stop})
	var output json.RawMessage
	var err error
	if run.flow.prepared {
		output, err = run.flow.run.ExecutePrepared(ctx)
	} else {
		output, err = run.flow.run.Resume(ctx)
	}
	releaseSlot()
	stopProgress()
	state, readErr := replayFlow(run.child, false)
	if readErr != nil || state.Status == "" || (state.Status == eventing.FlowInterrupted && err != nil && !errors.Is(err, flow.ErrInterrupted)) {
		state.Status = eventing.FlowFailed
		if failure := errors.Join(err, readErr); failure != nil {
			state.Error = failure.Error()
		}
	}
	detail, report := flowOutcome(run, state, output)
	a.recordFlowInvocation(run, state.Status, detail)
	if state.Status == eventing.FlowDone || state.Status == eventing.FlowWaiting {
		return "succeeded", ""
	}
	return string(state.Status), state.Error
}

func (a *AgentSession) recordFlowInvocation(run *asyncChild, status eventing.FlowStatus, detail string) {
	if err := a.AppendAuditEvent(eventing.NewBackgroundFlowInvocation(a.channelId, run.child.channelId, run.definition.Name, status, detail)); err != nil {
		a.logger.Warn("Record flow %s status: %v", run.child.channelId, err)
	}
}

func replayFlow(child *AgentSession, live bool) (flow.State, error) {
	events, err := child.AuditEvents()
	if err != nil {
		return flow.State{}, err
	}
	return flow.Replay(child.channelId, events, live)
}

func flowOutcome(run *asyncChild, state flow.State, output json.RawMessage) (detail, report string) {
	label := fmt.Sprintf("Flow %q (%s)", run.definition.Name, run.child.channelId)
	switch state.Status {
	case eventing.FlowDone:
		text := string(output)
		if len(output) != 0 && output[0] == '"' {
			if err := json.Unmarshal(output, &text); err != nil {
				text = string(output)
			}
		}
		report = label + " completed.\n\n" + text
		suffix := ""
		if len(report)+len(flowReportSuffix) > flowReportLimit {
			const name = "flow-result.txt"
			if err := run.flow.blobs.Write(context.Background(), name, []byte(text)); err == nil {
				suffix = "\n\nFull result: " + filepath.Join(run.child.SessionDir(), name)
			} else {
				run.child.logger.Warn("Save full flow result: %v", err)
				if state.Output != nil && state.Output.Blob != nil {
					suffix = "\n\nFull result (JSON): " + filepath.Join(run.child.SessionDir(), state.Output.Blob.Name)
				}
			}
		}
		report = boundedFlowReport(report, suffix)
		return report, report
	case eventing.FlowWaiting:
		if state.Pending != nil && state.Pending.Question != nil {
			q := state.Pending.Question
			detail = q.Prompt
			if len(q.Options) > 0 {
				detail += "\nOptions: " + strings.Join(q.Options, ", ")
			}
			if q.Default != nil {
				detail += "\nDefault: " + *q.Default
			}
			report = boundedFlowReport(fmt.Sprintf("%s is waiting for a user answer to %q.\n\n%s", label, state.Pending.Key, detail), "")
			return "", report
		}
	case eventing.FlowFailed, eventing.FlowInterrupted:
		return state.Error, boundedFlowReport(fmt.Sprintf("%s ended as %s.\n\n%s", label, state.Status, state.Error), "")
	}
	return state.Error, ""
}

func boundedFlowReport(text, suffix string) string {
	budget := flowReportLimit - len(flowReportSuffix)
	if len(text) <= budget {
		return text
	}
	cut := max(0, budget-len(suffix)-len("…"))
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + "…" + suffix
}

func (a *AgentSession) watchFlowProgress(ctx context.Context, run *asyncChild) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(flowProgressInterval)
		defer ticker.Stop()
		a.publishFlowProgress(ctx, run, ticker.C)
	}()
	return func() { cancel(); <-done }
}

func (a *AgentSession) publishFlowProgress(ctx context.Context, run *asyncChild, ticks <-chan time.Time) {
	last := ""
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok {
				return
			}
			line := a.flowProgress(run)
			if line == "" || line == last || ctx.Err() != nil {
				continue
			}
			last = line
			if err := a.PublishAuditEvent(eventing.NewStatusUpdated(a.channelId, eventing.AsyncRunFlow, line)); err != nil {
				a.logger.Warn("Publish flow progress: %v", err)
			}
		}
	}
}

func (a *AgentSession) flowProgress(run *asyncChild) string {
	state, err := replayFlow(run.child, true)
	if err != nil {
		a.logger.Warn("Read flow %s progress: %v", run.child.channelId, err)
		return ""
	}
	if state.Status != eventing.FlowRunning {
		return ""
	}
	state.ID = a.BackgroundFlowShortID(state.ID)
	return state.Progress()
}

func (a *AgentSession) BackgroundFlowShortID(id string) string {
	suffix, _ := strings.CutPrefix(id, a.channelId+"-flow-")
	if isFlowUUID(suffix) {
		return suffix[:4]
	}
	// Older runs have a timestamp suffix.
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("%x", hash[:2])
}

var flowNoticePattern = regexp.MustCompile(`(?s)\n*<caretz-flow-status>.*?</caretz-flow-status>`)

// StripFlowNotice removes flow status appended to a user's message.
func StripFlowNotice(content string) string {
	if !strings.Contains(content, "<caretz-flow-status>") {
		return content
	}
	return flowNoticePattern.ReplaceAllString(content, "")
}

func (a *AgentSession) withFlowNotice(content string, origin *eventing.MessageOrigin) string {
	if origin != nil {
		return content
	}
	a.asyncOwnedMu.Lock()
	var flows []*asyncChild
	for _, run := range a.backgroundRuns {
		if run.flow != nil {
			flows = append(flows, run)
		}
	}
	a.asyncOwnedMu.Unlock()
	var lines []string
	for _, run := range flows {
		if line := a.flowProgress(run); line != "" {
			lines = append(lines, line)
		}
	}
	slices.Sort(lines)
	if len(lines) == 0 {
		return content
	}
	return content + "\n\n<caretz-flow-status>\nActive background flows:\n" + strings.Join(lines, "\n") + "\n</caretz-flow-status>"
}

func flowRoleTools(session *AgentSession, names []string, readOnly bool) *tools.Registry {
	// Session tools, including flow controls, belong to the owning session.
	base := session.ToolRegistry().WithoutSessionTools()
	allowed := make([]string, 0, len(names))
	for _, name := range names {
		if name != "*" && !strings.EqualFold(name, callSubagentToolName) && !strings.EqualFold(name, tools.AskUserToolName) && base.IsToolEnabled(name) {
			allowed = append(allowed, name)
		}
	}
	registry := base.WithOnlyTools(allowed...)
	if readOnly {
		registry = registry.WithReadOnlyWorkspace()
	}
	return registry
}
