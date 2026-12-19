package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/makkalot/caretz/internal/tasks"
	"github.com/makkalot/caretz/lib/eventing"
)

// Worker statuses recorded with each attempt.
const (
	WorkerDone     = "LOOP_TASK_DONE"
	WorkerContinue = "LOOP_TASK_CONTINUE"
	WorkerBlocked  = "LOOP_TASK_BLOCKED"
)

// Handoff is a worker's report. Its prose is never evidence.
type Handoff struct {
	Result      string   `json:"result"`
	Notes       string   `json:"notes"`
	Discoveries []string `json:"discoveries"`
	// Invalid is set when the worker returned no valid handoff; its check
	// still decides whether the work is done.
	Invalid bool `json:"-"`
	// Crashed is why the worker's run broke off because its model could
	// not be reached. The work it did is kept, and its check still decides.
	Crashed string       `json:"-"`
	Stats   *tasks.Stats `json:"-"`
}

// WorkerCrashWait is how long the engine waits after a worker lost its
// model before it checks the work and lets the next attempt start, so a
// short outage does not use up the task's attempts.
const WorkerCrashWait = time.Minute

type PlanRequest struct {
	Reason string
	Mode   EvidenceMode
}

// Roles are the model calls of a goal. Each gets the state it may read. The
// planner explores the workspace itself. Verification runs on the verifier
// model: the reviewer reads the change with read-only tools, the prover tries
// to demonstrate each blocker or major finding, which the harness replays,
// then the judge decides from the checks and the proven review.
type Roles interface {
	Plan(ctx context.Context, state State, request PlanRequest) (Proposal, error)
	Work(ctx context.Context, state State, task Task) (Handoff, error)
	Review(ctx context.Context, state State, checks string) (Review, error)
	// Prove returns one proof per finding, in order.
	Prove(ctx context.Context, state State, findings []Finding) (Proved, error)
	Judge(ctx context.Context, state State, checks string, review Review) (Verdict, error)
}

// Exec runs deterministic checks.
type Exec interface {
	Workspace
	RunCheck(ctx context.Context, check Check) (CheckOutcome, error)
	ValidateCheck(ctx context.Context, check Check) error
}

// Store persists goal events. Sync refreshes the views derived from state
// after every event.
type Store interface {
	Load() ([]eventing.GoalEvent, error)
	Append(event eventing.GoalEvent) error
	Sync(state State) error
}

// Inputs move a goal. Each command parses into one.
type Input interface{ input() }

type Start struct {
	ID      string
	Goal    string
	Created CreatedData
}

// Approve, Revise and Retry may change role models; nil keeps them.
// Approve and Retry with Auto switch the goal to --auto from then on.
type Approve struct {
	Models *Models
	Auto   bool
}
type Revise struct {
	Edit   Edit
	Models *Models
}

// Answer resumes a paused goal. Defer records the answer without running
// the goal: the user continues it later with Resume. A deferred answer is
// never the user's own typing, so it cannot accept changed evidence and
// cannot start a replan.
type Answer struct {
	Text  string
	Defer bool
}
type Resume struct{}

// Retry replans a terminal goal; Reason is optional user feedback for it.
// An unattended goal approves the retried plan itself unless Attended.
type Retry struct {
	Models   *Models
	Reason   string
	Attended bool
	Auto     bool
}
type Stop struct{}

func (Start) input()   {}
func (Approve) input() {}
func (Revise) input()  {}
func (Answer) input()  {}
func (Resume) input()  {}
func (Retry) input()   {}
func (Stop) input()    {}

var ErrNoGoal = errors.New("no goal in this session")

// recordError marks a failure to record an event. The run cannot continue
// and the error is returned instead of ending the goal.
type recordError struct{ err error }

func (e recordError) Error() string { return e.err.Error() }
func (e recordError) Unwrap() error { return e.err }

type Engine struct {
	Store  Store
	Roles  Roles
	Exec   Exec
	Limits Limits
	Now    func() time.Time
	Notify func(ctx context.Context, message string)
	// Sleep waits for d or until ctx ends; nil uses a timer.
	Sleep func(ctx context.Context, d time.Duration) error

	state State
}

// State is the goal as of the last Load or Step.
func (e *Engine) State() State { return e.state }

// Load rebuilds the goal from its events.
func (e *Engine) Load() (State, bool, error) {
	events, err := e.Store.Load()
	if err != nil {
		return State{}, false, err
	}
	state, found, err := Replay(events)
	if err != nil {
		return state, found, err
	}
	e.state = state
	return state, found, nil
}

// Step applies one input and drives the goal until it needs the user again.
func (e *Engine) Step(ctx context.Context, in Input) (State, error) {
	state, found, err := e.Load()
	if start, ok := in.(Start); ok {
		if err != nil && !errors.Is(err, ErrLegacy) {
			return state, err
		}
		if err == nil && found && state.Stage.Active() {
			return state, fmt.Errorf("a goal is already active; use /goal:status or /goal:stop")
		}
		return e.start(ctx, start)
	}
	if err != nil {
		return state, err
	}
	switch in := in.(type) {
	case Approve:
		return e.approve(ctx, state, found, in)
	case Revise:
		return e.revise(ctx, state, found, in)
	case Answer:
		return e.answer(ctx, state, found, in)
	case Resume:
		if found && state.AnswerAwaitsPlan() {
			return e.planThenRun(ctx, nil, "plan after user answer")
		}
		if !found || (!state.Stage.Running() && state.Stage != Interrupted && state.Stage != OverBudget) {
			return state, resumeError(state, found)
		}
		return e.run(ctx)
	case Retry:
		return e.retry(ctx, state, found, in)
	case Stop:
		if !found {
			return state, ErrNoGoal
		}
		if state.Stage.Running() {
			return state, fmt.Errorf("cancel the active turn to stop this goal run")
		}
		if state.Stage.Terminal() {
			return state, nil
		}
		return e.end(EventStopped, "stopped by user")
	}
	return state, fmt.Errorf("unknown goal input %T", in)
}

func (e *Engine) approve(ctx context.Context, state State, found bool, in Approve) (State, error) {
	if !found || state.Stage != AwaitingApproval {
		return state, fmt.Errorf("goal is not awaiting_approval; use /goal:status")
	}
	if state.Question != "" {
		return state, fmt.Errorf("answer the pending goal question before approval")
	}
	if err := e.emit(EventApproved, "Goal plan approved", "", ApprovedData{Models: in.Models, Unattended: in.Auto}); err != nil {
		return e.state, err
	}
	return e.run(ctx)
}

func (e *Engine) revise(ctx context.Context, state State, found bool, in Revise) (State, error) {
	if !found {
		return state, ErrNoGoal
	}
	switch in.Edit.Target {
	case EditPlan:
		if state.Stage != AwaitingApproval {
			return state, fmt.Errorf("goal is not awaiting_approval; use /goal:status")
		}
		e.notify(ctx, "goal plan revision started")
		return e.planForApproval(ctx, []pending{{EventEditRequested, "Plan edit requested", "", EditData{Edit: in.Edit, Models: in.Models}}}, "user requested changes: "+in.Edit.Text)
	case EditEvidence:
		if !Allowed(EventEditRequested, state.Stage) {
			return state, fmt.Errorf("cancel the active turn before revising goal evidence")
		}
		e.notify(ctx, "goal evidence revision started")
		return e.planForApproval(ctx, []pending{{EventEditRequested, "Evidence edit requested", "", EditData{Edit: in.Edit, Models: in.Models}}}, "evidence change requested: "+in.Edit.Text)
	}
	return state, fmt.Errorf("unknown edit target %q", in.Edit.Target)
}

func (e *Engine) answer(ctx context.Context, state State, found bool, in Answer) (State, error) {
	if !found || (state.Stage != AwaitingInput && state.Stage != AwaitingApproval) || state.Question == "" {
		return state, fmt.Errorf("goal is not awaiting an answer; use /goal:status")
	}
	if in.Defer && len(state.TamperedEvidence) > 0 {
		return state, fmt.Errorf("changed evidence needs the user's own /goal:answer")
	}
	if state.PendingEvidence != nil {
		return e.decideEvidence(ctx, state, in)
	}
	if state.AwaitingBudget() {
		return e.decideBudget(ctx, state, in)
	}
	data := AnsweredData{Answer: in.Text}
	if len(state.TamperedEvidence) > 0 {
		// The user reviewed the changed evidence; accept it as the new baseline.
		data.Accepted = Freeze(e.Exec, state, true)
	}
	answered := pending{EventAnswered, "User answered", "", data}
	next, err := e.preview(answered)
	if err != nil {
		return state, err
	}
	if next.Stage == Planning && !in.Defer {
		return e.planThenRun(ctx, []pending{answered}, "plan after user answer")
	}
	// A background answer that needs a new plan is only recorded: the
	// planner runs when the user resumes, not inside the model's turn.
	if err := e.emit(answered.Type, answered.Summary, "", answered.Data); err != nil {
		return e.state, err
	}
	if in.Defer {
		return e.state, nil
	}
	return e.run(ctx)
}

func (e *Engine) retry(ctx context.Context, state State, found bool, in Retry) (State, error) {
	if !found {
		return state, ErrNoGoal
	}
	if !Allowed(EventRetryRequested, state.Stage) {
		return state, fmt.Errorf("cancel the active turn before retrying the goal")
	}
	if in.Auto && in.Attended {
		return state, fmt.Errorf("choose --auto or --no-auto, not both")
	}
	reason := "user requested retry"
	if exit := strings.TrimSpace(state.ExitReason); exit != "" {
		reason += " after: " + exit
	} else if question := strings.TrimSpace(state.Question); question != "" {
		reason += " while paused on: " + Preview(question, 300)
	}
	feedback := strings.TrimSpace(in.Reason)
	if feedback != "" {
		reason += "; user feedback: " + feedback
	}
	e.notify(ctx, "goal retry planning started")
	return e.planThenRun(ctx, []pending{{EventRetryRequested, "Retry requested", "", RetryData{Reason: reason, Feedback: feedback, Models: in.Models, Attended: in.Attended, Unattended: in.Auto}}}, reason)
}

func resumeError(state State, found bool) error {
	if found {
		switch state.Stage {
		case Stalled, Stopped:
			return fmt.Errorf("goal is %s; use /goal:retry", state.Stage)
		case AwaitingApproval:
			return fmt.Errorf("goal is awaiting approval; use /goal:approve")
		case AwaitingInput:
			return fmt.Errorf("goal is awaiting input; use /goal:answer")
		}
	}
	return fmt.Errorf("goal is not running; use /goal:status")
}

func (e *Engine) start(ctx context.Context, in Start) (State, error) {
	e.state = State{}
	if err := e.emitEvent(eventing.GoalEvent{Type: EventCreated, GoalID: in.ID, Goal: in.Goal, Summary: "Goal accepted"}, in.Created); err != nil {
		return e.state, err
	}
	e.notify(ctx, "goal planning started")
	state, err := e.planForApproval(ctx, nil, "initial plan")
	if err != nil {
		var recordErr recordError
		if !errors.As(err, &recordErr) {
			_, _ = e.end(EventInterrupted, err.Error())
		}
		return e.state, err
	}
	return e.runIfAutoApproved(ctx, state)
}

// runIfAutoApproved approves a plan awaiting approval and runs it when the
// goal approves its own plans (--yes, --auto) and nothing waits for the user;
// otherwise the goal waits.
func (e *Engine) runIfAutoApproved(ctx context.Context, state State) (State, error) {
	if state.Stage != AwaitingApproval || !state.AutoApprove || state.Question != "" || state.PendingEdit != nil {
		return state, nil
	}
	if err := e.emit(EventApproved, "Goal plan approved", "", ApprovedData{Auto: "approved by " + state.autoFlag()}); err != nil {
		return e.state, err
	}
	return e.run(ctx)
}

// pending is an event not yet recorded.
type pending struct {
	Type    string
	Summary string
	TaskID  string
	Data    any
}

// preview applies events to a copy of the state without recording them.
func (e *Engine) preview(events ...pending) (State, error) {
	scratch := e.state.Clone()
	for _, p := range events {
		event, err := e.build(scratch, p.Type, p.Summary, p.TaskID, p.Data)
		if err != nil {
			return scratch, err
		}
		if err := scratch.Apply(event); err != nil {
			return scratch, err
		}
	}
	return scratch, nil
}

// planForApproval plans after the given request events and records them
// with the plan only when planning succeeds, so a failed planner leaves the
// goal as it was.
// planThenRun plans after the given requests, then runs straight on when
// the goal approves its own plans (--yes, --auto).
func (e *Engine) planThenRun(ctx context.Context, requests []pending, reason string) (State, error) {
	state, err := e.planForApproval(ctx, requests, reason)
	if err != nil {
		return state, err
	}
	return e.runIfAutoApproved(ctx, state)
}

func (e *Engine) planForApproval(ctx context.Context, requests []pending, reason string) (State, error) {
	scratch, err := e.preview(requests...)
	if err != nil {
		return e.state, err
	}
	proposal, err := e.Roles.Plan(ctx, scratch, PlanRequest{Reason: reason, Mode: scratch.PlanMode})
	if err != nil {
		return e.state, err
	}
	data, err := PlanFromProposal(scratch, proposal, scratch.PlanMode)
	if err != nil {
		return e.state, err
	}
	for _, request := range requests {
		if err := e.emit(request.Type, request.Summary, request.TaskID, request.Data); err != nil {
			return e.state, err
		}
	}
	// A question with no plan to attach it to, or with --yes, waits for an
	// answer instead of approval.
	if data.Plan == nil && (e.state.AutoApprove || len(e.state.ActiveTaskIDs()) == 0) {
		asked := data
		asked.EvidenceChange = nil
		return e.state, e.pauseForPlanner(asked, data.Question)
	}
	summary := "Plan question"
	if data.Plan != nil {
		summary = fmt.Sprintf("Plan v%d created with %d tasks", e.state.PlanVersion+1, len(data.Plan.Tasks))
	}
	if err := e.emit(EventPlanCreated, summary, "", data); err != nil {
		return e.state, err
	}
	if data.Plan != nil {
		e.notify(ctx, PlanProgress(e.state))
	}
	return e.state, nil
}

// run drives the loop: work (worker, then its deterministic check) ->
// verify (evidence, regressions, review, judge) -> replan on any gap.
func (e *Engine) run(ctx context.Context) (State, error) {
	if err := e.startRun(); err != nil {
		return e.state, err
	}
	if len(e.state.Tasks) == 0 {
		return e.end(EventStalled, "no tasks were planned")
	}
	for {
		if err := ctx.Err(); err != nil {
			return e.end(EventInterrupted, err.Error())
		}
		var err error
		switch e.state.Stage {
		case Working:
			err = e.work(ctx)
		case Verifying:
			err = e.verify(ctx)
		case Replanning:
			err = e.replan(ctx)
		case AwaitingInput:
			if !e.state.AutoAcceptsEvidence() {
				return e.state, nil
			}
			// A failed revision leaves the goal paused for the user, as
			// when they accept the change themselves.
			if ok, err := e.acceptEvidence(ctx, *e.state.PendingEvidence, true); err != nil || !ok {
				return e.state, err
			}
			err = e.startRun()
		default:
			return e.state, nil
		}
		if err != nil {
			var recordErr recordError
			if errors.As(err, &recordErr) {
				return e.state, err
			}
			if ctx.Err() != nil {
				return e.end(EventInterrupted, ctx.Err().Error())
			}
			return e.end(EventStalled, err.Error())
		}
	}
}

// startRun starts the clock and freezes evidence files that exist now. A
// run started over budget is the user's /goal:resume: it grants another
// budget and continues where the goal stopped.
func (e *Engine) startRun() error {
	data := RunStartedData{Frozen: Freeze(e.Exec, e.state, false), BudgetGranted: e.state.Stage == OverBudget}
	summary := "Goal execution started"
	if data.BudgetGranted {
		summary = "Goal resumed with another budget"
	}
	return e.emit(EventRunStarted, summary, "", data)
}

// overBudget explains an exhausted budget, or returns "".
func (e *Engine) overBudget() string {
	limits := e.state.BudgetLimits(e.Limits)
	if limits.MaxTokens > 0 && e.state.TokensUsed >= limits.MaxTokens {
		return fmt.Sprintf("token budget exhausted: %d of %d tokens used", e.state.TokensUsed, limits.MaxTokens)
	}
	if limits.MaxActiveTime > 0 && e.state.Active(e.now()) >= limits.MaxActiveTime {
		return fmt.Sprintf("time budget exhausted: ran %s of %s", e.state.Active(e.now()).Round(time.Minute), limits.MaxActiveTime)
	}
	return ""
}

// budgetSpent asks the user whether to continue with another budget; an
// unattended goal has nobody to ask and ends over budget.
func (e *Engine) budgetSpent(reason string) error {
	if e.state.Unattended {
		_, err := e.end(EventBudgetExceeded, reason)
		return err
	}
	question := BudgetQuestion(reason, e.Limits)
	return e.emit(EventPaused, question, "", PausedData{Question: question, AskedBy: AskerBudget})
}

// decideBudget applies the user's answer to a budget question: stop ends
// the goal; anything else grants another budget and continues, passing
// text other than a plain yes on as guidance.
func (e *Engine) decideBudget(ctx context.Context, state State, in Answer) (State, error) {
	if in.Defer {
		return state, fmt.Errorf("only the user can grant the goal another budget; suggest /goal:answer continue or /goal:answer stop")
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return state, fmt.Errorf("answer continue, stop, or guidance to continue with")
	}
	data := AnsweredData{BudgetGranted: true}
	switch BudgetDecision(text) {
	case BudgetStop:
		return e.end(EventStopped, "the user stopped the goal when it ran out of budget")
	case "":
		data.Answer = text
	}
	if err := e.emit(EventAnswered, "User granted another budget", "", data); err != nil {
		return e.state, err
	}
	return e.run(ctx)
}

func (e *Engine) work(ctx context.Context) error {
	if due := e.state.baselineDue(); len(due) > 0 {
		return e.baseline(ctx, due)
	}
	index := e.state.NextTask()
	if index < 0 {
		if e.state.AllTasksDone() {
			e.notify(ctx, fmt.Sprintf("goal pass %d tasks done; final verification starting", e.state.Pass))
			return e.emit(EventVerificationStarted, "All tasks done; verifying the goal", "", nil)
		}
		return e.escalate(e.state.StuckFailures())
	}
	task := e.state.Tasks[index]
	if task.Status == TaskAttempted {
		return e.checkTask(ctx, index)
	}
	if reason := e.overBudget(); reason != "" {
		return e.budgetSpent(reason)
	}
	checkValid := false
	if strings.HasPrefix(task.CheckStatus, "pending-") && task.CheckStatus != "pending-self" {
		if err := e.Exec.ValidateCheck(ctx, task.Check); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			writer := strings.TrimPrefix(task.CheckStatus, "pending-")
			reason := fmt.Sprintf("check written by %s cannot run: %v", writer, err)
			return e.failTask(index, TaskCheckedData{TaskID: task.ID, Status: TaskFailed, Outcome: CheckOutcome{Status: CheckInvalid, Reason: reason}}, CheckInvalid, reason)
		}
		checkValid = true
	}
	position := ""
	if n, total, ok := e.state.PlanPosition(task.ID); ok {
		position = fmt.Sprintf(" %d/%d", n, total)
	}
	e.notify(ctx, fmt.Sprintf("goal pass %d task%s %s worker starting: %s", e.state.Pass, position, e.state.ShortTaskID(task.ID), Preview(task.Title, 80)))
	if err := e.emit(EventTaskStarted, fmt.Sprintf("Attempt %d started", task.Attempts+1), task.ID, TaskStartedData{TaskID: task.ID, CheckValid: checkValid}); err != nil {
		return err
	}
	handoff, err := e.Roles.Work(ctx, e.state, e.state.Tasks[index])
	if err != nil {
		return err
	}
	data := TaskWorkedData{TaskID: task.ID, Result: handoff.Result, Notes: handoff.Notes, Discoveries: handoff.Discoveries, Stats: handoff.Stats, Status: TaskAttempted, WorkerStatus: WorkerBlocked}
	switch {
	case handoff.Crashed != "":
		data.Result, data.Notes, data.WorkerStatus = "crashed", "worker run broke off: "+handoff.Crashed, WorkerContinue
	case handoff.Invalid:
		data.Result, data.Notes, data.WorkerStatus = "ok", "worker returned no valid handoff", WorkerContinue
	case handoff.Result == "ok":
		data.WorkerStatus = WorkerDone
	}
	switch data.Result {
	case "blocked":
		data.Status = TaskPending
	case "scope_changed":
		data.Status = TaskFailed
	}
	if err := e.emit(EventTaskWorked, Compact(data.Notes, 500), task.ID, data); err != nil {
		return err
	}
	if handoff.Crashed != "" {
		// The check then runs, and a failing one retries the task as usual.
		e.notify(ctx, fmt.Sprintf("goal worker lost its model; checking its work in %s: %s", WorkerCrashWait, Preview(handoff.Crashed, 120)))
		return e.sleep(ctx, WorkerCrashWait)
	}
	e.notify(ctx, "goal worker finished: "+Preview(task.Title, 80))
	task = e.state.Tasks[index]
	if data.Result == "blocked" && task.Kind != KindCheck {
		if touched := e.state.ProtectedFilesIn(task.LastOutcome + "\n" + task.NextAction); len(touched) > 0 {
			// No one can grant a work task write access to evidence; asking
			// the user only reruns the same task. The plan must change.
			return e.escalate([]Failure{{Source: "task " + task.ID, Status: "scope_changed", Reason: "work task " + e.state.ShortTaskID(task.ID) + " must change protected evidence files (" + strings.Join(touched, ", ") + "), which work tasks can never write and no one can unlock: move that change into a check task, or revise the evidence. Worker said: " + DefaultString(task.LastOutcome, "blocked")}})
		}
	}
	switch data.Result {
	case "blocked":
		return e.pauseForWorker(task, fmt.Sprintf("Task %s (%s) is blocked: %s\nAnswer with the decision or grant the access; the task then reruns.", e.state.ShortTaskID(task.ID), task.Title, DefaultString(task.LastOutcome, "no details")))
	case "scope_changed":
		return e.escalate([]Failure{{Source: "task " + task.ID, Status: "scope_changed", Reason: DefaultString(task.LastOutcome, "worker reported the task is wrong as written")}})
	}
	return nil
}

// failTask records a task that cannot pass as written and escalates.
func (e *Engine) failTask(index int, data TaskCheckedData, status, reason string) error {
	if err := e.emit(EventTaskChecked, data.Outcome.Reason, data.TaskID, data); err != nil {
		return err
	}
	return e.escalate([]Failure{TaskFailure(e.state.Tasks[index], status, reason)})
}

// checkTask runs a task's deterministic check after its worker.
func (e *Engine) checkTask(ctx context.Context, index int) error {
	task := e.state.Tasks[index]
	data := TaskCheckedData{TaskID: task.ID}
	if strings.HasPrefix(task.CheckStatus, "pending-") {
		if err := e.Exec.ValidateCheck(ctx, task.Check); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			reason := "check cannot run after the task: " + err.Error()
			data.Status, data.Outcome = TaskFailed, CheckOutcome{Status: CheckInvalid, Reason: reason}
			return e.failTask(index, data, CheckInvalid, reason)
		}
		data.CheckValid = true
	}
	outcome, err := e.Exec.RunCheck(ctx, task.Check)
	if err != nil {
		return err
	}
	if outcome.Status == CheckPassed && task.Kind == KindCheck {
		if outcome, data.Baseline, err = e.checkWrittenEvidence(ctx, task, outcome); err != nil {
			return err
		}
	}
	data.Outcome, data.Ran = outcome, true
	return e.settleCheck(ctx, index, data)
}

// settleCheck records a task check that ran and decides what follows it:
// done, another attempt, a failed task, or a pause for blocked access.
func (e *Engine) settleCheck(ctx context.Context, index int, data TaskCheckedData) error {
	task, outcome := e.state.Tasks[index], data.Outcome
	switch outcome.Status {
	case CheckPassed:
		data.Status = TaskDone
		done := e.state.Clone()
		done.Tasks[index].Status = TaskDone
		// Check tasks may write evidence; freeze what now exists.
		data.Frozen = Freeze(e.Exec, done, task.Kind == KindCheck)
		if err := e.emit(EventTaskChecked, outcome.Reason, task.ID, data); err != nil {
			return err
		}
		e.notify(ctx, "goal task check passed: "+Preview(task.Title, 80))
		return nil
	case CheckFailed:
		// Retry while each attempt fails differently; the same failure twice
		// means the task as written makes no progress. Output that varies
		// from run to run, such as temp file names, never looks the same,
		// so the attempts since the last revise are capped as well.
		same := OutcomeKey(outcome) == task.LastFailureKey
		attempts := task.Attempts - task.RevisedAt
		if !same && attempts < MaxTaskAttempts {
			data.Status = TaskPending
			if err := e.emit(EventTaskChecked, outcome.Reason, task.ID, data); err != nil {
				return err
			}
			e.notify(ctx, "goal task check failed; retrying with the check output: "+Preview(outcome.Reason, 120))
			return nil
		}
		data.Status = TaskFailed
		how := "failed the same way"
		if !same {
			how = "still failing"
		}
		return e.failTask(index, data, CheckFailed, fmt.Sprintf("%s after %d attempts: %s", how, attempts, outcome.Reason))
	case CheckInvalid:
		data.Status = TaskFailed
		return e.failTask(index, data, CheckInvalid, outcome.Reason)
	case CheckEnvBlocked:
		// The work is kept; after the user unblocks it, only the check reruns.
		data.Status = TaskAttempted
		if err := e.emit(EventTaskChecked, outcome.Reason, task.ID, data); err != nil {
			return err
		}
		blocked := []Failure{{Source: e.state.ShortTaskID(task.ID), Check: task.Check.Label(), Key: task.Check.Key(), Status: outcome.Status, Reason: outcome.Reason, Tail: outcome.Tail}}
		return e.pauseBlocked(fmt.Sprintf("The check `%s` for task %s was blocked by the environment: %s\n%s\nGrant the access (for example in the sandbox settings) and answer to rerun the check, or revise the plan with /goal:evidence --edit.", task.Check.Label(), e.state.ShortTaskID(task.ID), outcome.Reason, blockedTails(blocked)), blocked)
	}
	return fmt.Errorf("checker returned unknown status %q", outcome.Status)
}

type evidenceReport struct {
	checks     CheckTally
	failures   []Failure
	envBlocked []Failure
	// suspect lists passing checks whose output reports a failure.
	suspect []Failure
	details string
}

// runEvidence runs every approved evidence check, then each distinct check
// of a done work task as a regression. A task check that runs the same
// script as an evidence check runs once. A check task's check is not rerun:
// it shows the verification was written, often by passing while that
// verification still fails, and the work that follows rightly breaks it;
// the checks of the work tasks guard the behavior.
func (e *Engine) runEvidence(ctx context.Context) (evidenceReport, error) {
	type namedCheck struct {
		source string
		check  Check
		note   string
	}
	var checks []namedCheck
	seen := map[string]bool{}
	for _, item := range e.state.Evidence.Items {
		checks = append(checks, namedCheck{item.ID, item.Check, baselineNote(item)})
		seen[item.Check.ScriptKey()] = true
	}
	evidenceTotal := len(checks)
	for _, task := range e.state.Tasks {
		if task.Status != TaskDone || task.Kind == KindCheck || task.Check.Empty() || seen[task.Check.ScriptKey()] {
			continue
		}
		seen[task.Check.ScriptKey()] = true
		checks = append(checks, namedCheck{"regression " + task.ID, task.Check, ""})
	}
	report := evidenceReport{checks: CheckTally{RegressionTotal: len(checks) - evidenceTotal}}
	var details []string
	for i, item := range checks {
		outcome, err := e.Exec.RunCheck(ctx, item.check)
		if err != nil {
			return report, err
		}
		status := outcome.Status
		if outcome.Suspect {
			status += ", but the output reports a failure: judge whether it is real"
		}
		if item.note != "" {
			status += "; " + item.note
		}
		details = append(details, fmt.Sprintf("%s | %s | %s (exit %d)\n%s", item.source, item.check.Label(), status, outcome.ExitCode, Compact(outcome.Tail, 1200)))
		e.notify(ctx, fmt.Sprintf("goal check %d/%d %s %s: %s", i+1, len(checks), strings.Replace(item.source, e.state.ID+"-", "", 1), outcome.Status, Preview(item.check.Label(), 100)))
		if outcome.Status == CheckPassed {
			if outcome.Suspect {
				report.suspect = append(report.suspect, Failure{Source: item.source, Check: item.check.Label(), Key: item.check.Key(), Status: outcome.Status, Reason: outcome.Reason, Tail: outcome.Tail})
			}
			if i < evidenceTotal {
				report.checks.EvidencePassed++
			} else {
				report.checks.RegressionPassed++
			}
			continue
		}
		failure := Failure{Source: item.source, Check: item.check.Label(), Key: item.check.Key(), Status: outcome.Status, Reason: outcome.Reason, Tail: outcome.Tail}
		if outcome.Status == CheckEnvBlocked {
			report.envBlocked = append(report.envBlocked, failure)
		} else {
			report.failures = append(report.failures, failure)
		}
	}
	report.details = strings.Join(details, "\n\n")
	return report, nil
}

func (e *Engine) verify(ctx context.Context) error {
	if tampered := Tampered(e.Exec, e.state); len(tampered) > 0 {
		return e.pause(AskerHarness, TamperedQuestion(tampered), tampered, nil)
	}
	e.notify(ctx, "goal overall verification started")
	report, err := e.runEvidence(ctx)
	if err != nil {
		return err
	}
	data := VerificationData{Checks: report.checks, Failures: report.failures, EnvBlocked: report.envBlocked, PrevEvidenceFailures: e.state.PrevEvidenceFailures}
	if len(report.envBlocked) > 0 {
		if err := e.emit(EventVerificationFinished, "Verification blocked by the environment", "", data); err != nil {
			return err
		}
		return e.pauseBlocked("Verification was blocked by the environment, which work cannot fix:\n- "+strings.Join(FailureLines(report.envBlocked), "\n- ")+"\n"+blockedTails(report.envBlocked)+"\nGrant the access (for example in the sandbox settings) and answer to rerun verification, or revise the evidence with /goal:evidence --edit.", report.envBlocked)
	}
	if len(report.failures) > 0 {
		stuck := e.stuckEvidence(report.failures, &data)
		if err := e.emit(EventVerificationFinished, "Verification failed: "+SummarizeFailures(report.failures), "", data); err != nil {
			return err
		}
		escalated := EscalatedData{Failures: report.failures, Suspect: report.suspect}
		if len(stuck) > 0 {
			if !e.state.Unattended {
				return e.pause(AskerHarness, EvidenceQuestion(stuck), nil, report.failures)
			}
			// Unattended, the planner may propose an evidence change
			// instead; the no-progress stall bounds the retries.
			escalated.Skipped = "approved evidence kept failing in a way the work cannot fix: " + SummarizeFailures(stuck)
		}
		e.notify(ctx, "goal overall check found a gap: "+Preview(SummarizeFailures(report.failures), 160))
		// The reviewer and judge, who weigh suspect passes, do not run
		// now, so the planner hears about them instead.
		return e.emit(EventEscalated, SummarizeFailures(report.failures), "", escalated)
	}
	if err := e.emit(EventVerificationFinished, fmt.Sprintf("Passed %d goal checks and %d/%d regression checks", report.checks.EvidencePassed, report.checks.RegressionPassed, report.checks.RegressionTotal), "", data); err != nil {
		return err
	}
	e.notify(ctx, "goal review started")
	review, err := e.Roles.Review(ctx, e.state, report.details)
	if err != nil {
		return err
	}
	if review, err = e.prove(ctx, review); err != nil {
		return err
	}
	if err := e.emit(EventReviewed, fmt.Sprintf("Review: %d findings (%d blocking)", len(review.Findings), review.BlockingFindings()), "", ReviewedData{Review: review, Tokens: review.Tokens}); err != nil {
		return err
	}
	e.notify(ctx, ReviewProgress(review))
	verdict, err := e.Roles.Judge(ctx, e.state, report.details, review)
	if err != nil {
		return err
	}
	if err := e.emit(EventJudged, Compact(verdict.Reason, 300), "", JudgedData{Verdict: verdict, Tokens: verdict.Tokens}); err != nil {
		return err
	}
	e.notify(ctx, VerdictProgress(e.state.Summary, review, verdict))
	if verdict.Done {
		_, err := e.end(EventCompleted, verdict.Reason)
		return err
	}
	return e.escalate(verdict.Failures(review))
}

// prove sends the claimed findings without a proof to the prover, blockers
// first, at most MaxProvedFindings of them. The rest are skipped and cannot
// block. Prover tokens are added to the review's.
func (e *Engine) prove(ctx context.Context, review Review) (Review, error) {
	var candidates []int
	for i, finding := range review.Findings {
		if finding.Claimed() && finding.Proof == nil {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return review, nil
	}
	blockersFirst := func(i int) int {
		if review.Findings[i].Severity == "blocker" {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(candidates, func(a, b int) int { return blockersFirst(a) - blockersFirst(b) })
	if len(candidates) > MaxProvedFindings {
		for _, i := range candidates[MaxProvedFindings:] {
			review.Findings[i].Proof = &Proof{Status: ProofSkipped, Reason: fmt.Sprintf("over the limit of %d proved findings per round", MaxProvedFindings)}
		}
		candidates = candidates[:MaxProvedFindings]
	}
	findings := make([]Finding, len(candidates))
	for n, i := range candidates {
		findings[n] = review.Findings[i]
	}
	e.notify(ctx, fmt.Sprintf("goal prover started: %d findings", len(findings)))
	proved, err := e.Roles.Prove(ctx, e.state, findings)
	if err != nil {
		return review, err
	}
	if len(proved.Proofs) != len(findings) {
		return review, fmt.Errorf("prover returned %d proofs for %d findings", len(proved.Proofs), len(findings))
	}
	for n, i := range candidates {
		proof := proved.Proofs[n]
		review.Findings[i].Proof = &proof
	}
	review.Tokens += proved.Tokens
	return review, nil
}

// stuckEvidence returns the evidence failures that work cannot fix: checks
// that cannot run as written, or, when only evidence fails, the same
// evidence failing again after a replan. Replans cannot change approved
// evidence, so only the user can unblock these.
func (e *Engine) stuckEvidence(failures []Failure, data *VerificationData) []Failure {
	ids := e.state.EvidenceFailureIDs(failures)
	repeated := ids != nil && slices.Equal(ids, e.state.PrevEvidenceFailures)
	data.PrevEvidenceFailures = ids
	if repeated {
		return failures
	}
	evidence := make(map[string]bool, len(e.state.Evidence.Items))
	for _, item := range e.state.Evidence.Items {
		evidence[item.ID] = true
	}
	var invalid []Failure
	for _, failure := range failures {
		if evidence[failure.Source] && failure.Status == CheckInvalid {
			invalid = append(invalid, failure)
		}
	}
	return invalid
}

func (e *Engine) replan(ctx context.Context) error {
	if reason := e.overBudget(); reason != "" {
		return e.budgetSpent(reason)
	}
	if e.state.NoProgressPasses >= 2 {
		_, err := e.end(EventStalled, "no progress: the same failures repeated across two passes: "+SummarizeFailures(e.state.Failures))
		return err
	}
	// A check that failed again after a replan needs a person; the user's
	// answer then goes to this replan. Unattended, the planner tries again.
	reason, skipped := fmt.Sprintf("replan after pass %d", e.state.Pass), ""
	if len(e.state.Repeated) > 0 && e.state.Answer == "" {
		if !e.state.Unattended {
			return e.pause(AskerHarness, RepeatedQuestion(e.state.Repeated), nil, nil)
		}
		skipped = "checks failed again after the planner changed course: " + SummarizeFailures(e.state.Repeated)
		reason += "; " + skipped + ". Take a different approach, or propose an evidence_change if the evidence itself is wrong"
	}
	e.notify(ctx, "goal revising remaining plan")
	proposal, err := e.Roles.Plan(ctx, e.state, PlanRequest{Reason: reason, Mode: EvidenceLocked})
	if err != nil {
		return err
	}
	data, err := PlanFromProposal(e.state, proposal, EvidenceLocked)
	if err != nil {
		return err
	}
	if data.Plan == nil {
		if change := data.EvidenceChange; change != nil {
			// The run loop accepts it when the goal runs unattended.
			question := EvidenceChangeQuestion(e.state, *change)
			if changes, _ := e.state.AutoEvidenceChanges(); e.state.Unattended && changes >= MaxAutoEvidenceChanges {
				question += fmt.Sprintf("\nThis goal already accepted %d evidence changes without you, so it asks about this one.", changes)
			}
			return e.pauseForPlanner(data, question)
		}
		return e.pauseForPlanner(data, data.Question)
	}
	data.Skipped = skipped
	if err := e.emit(EventReplanned, fmt.Sprintf("Revised plan v%d", e.state.PlanVersion+1), "", data); err != nil {
		return err
	}
	e.notify(ctx, PlanProgress(e.state))
	return nil
}

// decideEvidence applies the user's decision on the planner's evidence
// change. Accepting runs it as an evidence revision and continues once the
// revised plan uses exactly the accepted evidence; keeping the evidence
// replans within it; any other answer is the user's own evidence change.
func (e *Engine) decideEvidence(ctx context.Context, state State, in Answer) (State, error) {
	if in.Defer {
		return state, fmt.Errorf("only the user can decide on an evidence change; suggest /goal:answer accept, keep, or their own change")
	}
	change := *state.PendingEvidence
	switch EvidenceDecision(in.Text) {
	case EvidenceKeep:
		data := AnsweredData{Answer: "Keep the approved evidence and plan within it; do not propose this evidence change again.", KeptEvidence: change.Key()}
		if err := e.emit(EventAnswered, "User kept the approved evidence", "", data); err != nil {
			return e.state, err
		}
		return e.run(ctx)
	case EvidenceAccept:
		if ok, err := e.acceptEvidence(ctx, change, false); err != nil || !ok {
			return e.state, err
		}
		return e.run(ctx)
	}
	text := strings.TrimSpace(in.Text)
	if text == "" {
		return state, fmt.Errorf("answer accept, keep, or describe your own evidence change")
	}
	e.notify(ctx, "goal evidence revision started")
	return e.planForApproval(ctx, []pending{{EventEditRequested, "Evidence edit requested", "", EditData{Edit: Edit{Target: EditEvidence, Text: text}}}}, "evidence change requested: "+text)
}

// acceptEvidence runs an accepted evidence change as an evidence revision
// and approves the revised plan, reporting whether the goal may run on. The
// user's own accept approves only a plan with exactly the accepted evidence;
// a plan that departs from it waits for their review. An unattended goal
// (auto) approves either and records why.
func (e *Engine) acceptEvidence(ctx context.Context, change EvidenceChange, auto bool) (bool, error) {
	edit := EditData{Edit: Edit{Target: EditEvidence, Text: AcceptedEvidenceText(change)}}
	summary, reason := "Evidence change accepted", "the user accepted the planner's evidence change"
	if auto {
		edit.AutoAccepted = &change
		summary, reason = "Evidence change accepted by --auto", "the unattended goal accepted the planner's evidence change"
		e.notify(ctx, "goal accepted an evidence change without you (see /goal:report): "+Preview(change.Why, 160))
	} else {
		e.notify(ctx, "goal evidence change accepted; revising the plan")
	}
	state, err := e.planForApproval(ctx, []pending{{EventEditRequested, summary, "", edit}}, reason)
	if err != nil || state.Stage != AwaitingApproval || state.Question != "" {
		return false, err
	}
	approval := ApprovedData{}
	if auto {
		approval.Auto = "revised around the evidence change --auto accepted"
	}
	if !SameEvidenceChecks(state.Evidence.Items, change.Evidence) {
		if !auto {
			return false, nil
		}
		approval.Auto = "its evidence departs from the change --auto accepted; compare the evidence below"
	}
	return true, e.emit(EventApproved, "Accepted evidence change approved", "", approval)
}

func (e *Engine) escalate(failures []Failure) error {
	return e.emit(EventEscalated, SummarizeFailures(failures), "", EscalatedData{Failures: failures})
}

// pause asks the user a question on behalf of asker (AskerPlanner,
// AskerHarness; a worker's question goes through pauseForWorker).
func (e *Engine) pause(asker, question string, tampered []string, failures []Failure) error {
	return e.emit(EventPaused, question, "", PausedData{Question: question, AskedBy: asker, Tampered: tampered, Failures: failures})
}

// pauseForPlanner asks the user the planner's question, or its evidence
// change, keeping what the planner spent and learned.
func (e *Engine) pauseForPlanner(data PlanData, question string) error {
	return e.emit(EventPaused, question, "", PausedData{Question: question, AskedBy: AskerPlanner, EvidenceChange: data.EvidenceChange, Tokens: data.Tokens, Investigations: data.Investigations})
}

// pauseForWorker asks the user what the worker of task needs.
func (e *Engine) pauseForWorker(task Task, question string) error {
	return e.emit(EventPaused, question, task.ID, PausedData{Question: question, AskedBy: AskerWorker, TaskID: task.ID})
}

// pauseBlocked asks the user to unblock checks the sandbox refused.
func (e *Engine) pauseBlocked(question string, blocked []Failure) error {
	return e.emit(EventPaused, question, "", PausedData{Question: question, AskedBy: AskerHarness, Blocked: blocked})
}

// blockedTailLines is how much output of each blocked check the pause
// question shows; /goal:why shows the stored tail in full.
const blockedTailLines = 8

func blockedTails(blocked []Failure) string {
	var b strings.Builder
	for _, failure := range blocked {
		if tail := LastLines(failure.Tail, blockedTailLines); tail != "" {
			fmt.Fprintf(&b, "Output of %s (last lines):\n%s\n", failure.Source, tail)
		}
	}
	b.WriteString("Run /goal:why for the full output.")
	return b.String()
}

// end records a terminal event.
func (e *Engine) end(eventType, reason string) (State, error) {
	err := e.emit(eventType, reason, "", EndedData{Reason: reason})
	return e.state, err
}

func (e *Engine) emit(eventType, summary, taskID string, data any) error {
	event, err := e.build(e.state, eventType, summary, taskID, data)
	if err != nil {
		return recordError{err}
	}
	return e.record(event)
}

func (e *Engine) emitEvent(event eventing.GoalEvent, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return recordError{err}
	}
	event.Revision, event.At, event.Data = e.state.Revision+1, e.now(), payload
	return e.record(event)
}

func (e *Engine) build(state State, eventType, summary, taskID string, data any) (eventing.GoalEvent, error) {
	event := eventing.GoalEvent{Type: eventType, GoalID: state.ID, Revision: state.Revision + 1, At: e.now(), Summary: Compact(summary, 300), TaskID: taskID}
	if data != nil {
		payload, err := json.Marshal(data)
		if err != nil {
			return event, err
		}
		event.Data = payload
	}
	return event, nil
}

// record applies an event to a copy of the state, persists it, and only
// then adopts the new state.
func (e *Engine) record(event eventing.GoalEvent) error {
	next := e.state.Clone()
	if err := next.Apply(event); err != nil {
		return recordError{err}
	}
	event.Stage = eventLabels[event.Type]
	event.Status, event.NextAction = next.Stage.String(), next.NextCommand()
	if event.TaskID != "" {
		if index := next.TaskIndex(event.TaskID); index >= 0 {
			event.TaskTitle, event.TaskStatus = Compact(next.Tasks[index].Title, 120), string(next.Tasks[index].Status)
		}
	}
	if err := e.Store.Append(event); err != nil {
		return recordError{err}
	}
	e.state = next
	if err := e.Store.Sync(next); err != nil {
		return recordError{err}
	}
	return nil
}

// eventLabels name each event's step in timelines.
var eventLabels = map[string]string{
	EventCreated: "created", EventPlanCreated: "planning",
	EventApproved: "approval", EventRunStarted: "running", EventBaselineChecked: "baseline", EventTaskStarted: "task", EventTaskWorked: "task",
	EventTaskChecked: "task-check", EventVerificationStarted: "verify", EventVerificationFinished: "verification",
	EventReviewed: "review", EventJudged: "judge", EventEscalated: "escalation", EventReplanned: "replanning",
	EventPaused: "paused", EventAnswered: "answer", EventEditRequested: "edit", EventRetryRequested: "retry",
	EventInterrupted: "interrupted", EventCompleted: "done", EventStopped: "stopped", EventStalled: "stalled",
	EventBudgetExceeded: "budget",
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) notify(ctx context.Context, message string) {
	if e.Notify != nil {
		e.Notify(ctx, message)
	}
}

func (e *Engine) sleep(ctx context.Context, d time.Duration) error {
	if e.Sleep != nil {
		return e.Sleep(ctx, d)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
