package goal

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/makkalot/caretz/lib/eventing"
)

// ErrLegacy marks a goal recorded by an older caretz, whose events do not
// carry the data needed to rebuild it.
var ErrLegacy = errors.New("this goal was recorded by an older caretz and cannot be continued; start a new /goal")

// transitions lists the stages each event may be applied in. An event in any
// other stage is a bug in the engine, never a user error.
var transitions = map[string][]Stage{
	EventCreated:              {StageNone},
	EventPlanCreated:          {Planning},
	EventApproved:             {AwaitingApproval},
	EventRunStarted:           {Working, Verifying, Replanning, Interrupted, OverBudget},
	EventBaselineChecked:      {Working},
	EventTaskStarted:          {Working},
	EventTaskWorked:           {Working},
	EventTaskChecked:          {Working},
	EventVerificationStarted:  {Working},
	EventVerificationFinished: {Verifying},
	EventReviewed:             {Verifying},
	EventJudged:               {Verifying},
	EventEscalated:            {Working, Verifying},
	EventReplanned:            {Replanning},
	EventPaused:               {Planning, Working, Verifying, Replanning},
	EventAnswered:             {AwaitingInput, AwaitingApproval},
	EventEditRequested:        {AwaitingApproval, AwaitingInput, Done, Stalled, Stopped, OverBudget, Interrupted},
	EventRetryRequested:       {AwaitingApproval, AwaitingInput, Done, Stalled, Stopped, OverBudget, Interrupted},
	EventInterrupted:          {Planning, Working, Verifying, Replanning},
	EventCompleted:            {Verifying},
	EventStalled:              {Working, Verifying, Replanning},
	EventStopped:              {Planning, AwaitingApproval, AwaitingInput, Working, Verifying, Replanning, Interrupted},
	EventBudgetExceeded:       {Working, Replanning},
}

// Allowed reports whether an event of eventType may be applied in stage.
func Allowed(eventType string, stage Stage) bool {
	for _, allowed := range transitions[eventType] {
		if allowed == stage {
			return true
		}
	}
	return false
}

// Replay folds the events of the latest goal in a session log. found is
// false when the session has no goal.
func Replay(events []eventing.GoalEvent) (state State, found bool, err error) {
	start := -1
	for i := range events {
		if events[i].Type == EventCreated {
			start = i
		}
	}
	if start < 0 {
		return State{}, false, nil
	}
	if len(events[start].Data) == 0 {
		return State{}, true, ErrLegacy
	}
	for _, event := range events[start:] {
		if err := state.Apply(event); err != nil {
			return state, true, fmt.Errorf("replay goal %s revision %d: %w", event.GoalID, event.Revision, err)
		}
	}
	return state, true, nil
}

// Clone returns a deep copy, so a failed append cannot leave a half-applied
// state behind.
func (s State) Clone() State {
	data, err := json.Marshal(s)
	if err != nil {
		panic(fmt.Sprintf("clone goal state: %v", err))
	}
	var clone State
	if err := json.Unmarshal(data, &clone); err != nil {
		panic(fmt.Sprintf("clone goal state: %v", err))
	}
	return clone
}

func decode[T any](event eventing.GoalEvent) (T, error) {
	var data T
	if len(event.Data) == 0 {
		return data, nil
	}
	err := json.Unmarshal(event.Data, &data)
	return data, err
}

// Apply folds one event into the state.
func (s *State) Apply(event eventing.GoalEvent) error {
	if _, known := transitions[event.Type]; !known {
		return fmt.Errorf("unknown goal event %q", event.Type)
	}
	if !Allowed(event.Type, s.Stage) {
		return fmt.Errorf("goal event %s is not allowed in stage %s", event.Type, s.Stage)
	}
	if event.Type != EventCreated && event.GoalID != s.ID {
		return fmt.Errorf("goal event for %s applied to goal %s", event.GoalID, s.ID)
	}
	if event.Revision != s.Revision+1 {
		return fmt.Errorf("goal event revision %d does not follow %d", event.Revision, s.Revision)
	}
	if err := s.apply(event); err != nil {
		return fmt.Errorf("%s: %w", event.Type, err)
	}
	s.Revision = event.Revision
	return nil
}

// on decodes the event's data and passes it to handle.
func on[T any](event eventing.GoalEvent, handle func(T) error) error {
	data, err := decode[T](event)
	if err != nil {
		return err
	}
	return handle(data)
}

// apply dispatches one event to the handler for its type.
func (s *State) apply(event eventing.GoalEvent) error {
	at := event.At
	switch event.Type {
	case EventCreated:
		return on(event, func(d CreatedData) error { s.applyCreated(event, d); return nil })
	case EventPlanCreated:
		return on(event, s.applyPlanCreated)
	case EventApproved:
		return on(event, s.applyApproved)
	case EventRunStarted:
		return on(event, func(d RunStartedData) error { return s.applyRunStarted(d, at) })
	case EventBaselineChecked:
		return on(event, func(d BaselineData) error { s.applyBaselineChecked(d); return nil })
	case EventTaskStarted:
		return on(event, s.applyTaskStarted)
	case EventTaskWorked:
		return on(event, s.applyTaskWorked)
	case EventTaskChecked:
		return on(event, s.applyTaskChecked)
	case EventVerificationStarted:
		s.Stage = Verifying
		return nil
	case EventVerificationFinished:
		return on(event, func(d VerificationData) error { s.applyVerificationFinished(d); return nil })
	case EventReviewed:
		return on(event, func(d ReviewedData) error { s.applyReviewed(d, at); return nil })
	case EventJudged:
		return on(event, func(d JudgedData) error { s.applyJudged(d); return nil })
	case EventEscalated:
		return on(event, func(d EscalatedData) error { s.applyEscalated(d); return nil })
	case EventReplanned:
		return on(event, s.applyReplanned)
	case EventPaused:
		return on(event, func(d PausedData) error { s.applyPaused(d, at); return nil })
	case EventAnswered:
		return on(event, s.applyAnswered)
	case EventEditRequested:
		return on(event, s.applyEditRequested)
	case EventRetryRequested:
		return on(event, func(d RetryData) error { s.applyRetryRequested(d); return nil })
	case EventCompleted, EventStalled, EventStopped, EventInterrupted, EventBudgetExceeded:
		return on(event, func(d EndedData) error { s.applyEnded(event.Type, d, at); return nil })
	}
	return nil
}

func (s *State) applyCreated(event eventing.GoalEvent, data CreatedData) {
	*s = State{
		ID: event.GoalID, Goal: event.Goal, SessionID: data.SessionID, Adapter: data.Adapter,
		Stage: Planning, PlanMode: EvidenceProposal, AutoApprove: data.AutoApprove || data.Unattended, Unattended: data.Unattended, Models: data.Models,
		BaseRevision: data.BaseRevision, StartDirty: data.StartDirty, References: data.References,
		Pass: 1, Evidence: Evidence{Version: 1},
	}
}

func (s *State) applyPlanCreated(data PlanData) error {
	if err := s.applyPlan(data); err != nil {
		return err
	}
	s.TokensUsed += data.Tokens
	s.Stage = AwaitingApproval
	return nil
}

func (s *State) applyApproved(data ApprovedData) error {
	if s.Question != "" {
		return fmt.Errorf("the plan has an unanswered question")
	}
	if data.Models != nil {
		s.Models = s.Models.Override(*data.Models)
	}
	if data.Auto != "" {
		s.decide(DecisionPlan, fmt.Sprintf("Approved plan v%d: %s", s.PlanVersion, data.Auto))
	}
	if data.Unattended {
		s.goUnattended(fmt.Sprintf("You approved plan v%d and switched the goal to --auto", s.PlanVersion))
	}
	if s.StartEvidence == nil {
		s.StartEvidence = append([]EvidenceItem{}, s.Evidence.Items...)
	}
	s.PendingEdit, s.Approved, s.Stage = nil, true, Working
	return nil
}

func (s *State) applyRunStarted(data RunStartedData, at time.Time) error {
	if (s.Stage == OverBudget) != data.BudgetGranted {
		return fmt.Errorf("a run after over_budget, and only that, grants another budget")
	}
	if data.BudgetGranted {
		if !s.PausedFrom.Running() {
			return fmt.Errorf("over_budget goal has no step to continue")
		}
		s.BudgetGrants++
		s.Stage, s.ExitReason = s.PausedFrom, ""
		s.logf("", "user granted budget %d", s.BudgetGrants+1)
	}
	for i := range s.Tasks {
		if s.Tasks[i].Status == TaskRunning {
			// The previous process died mid-worker; rerun that attempt.
			s.Tasks[i].Status = TaskPending
		}
	}
	s.mergeFrozen(data.Frozen)
	if s.Stage == Interrupted {
		s.Stage, s.ExitReason = s.PausedFrom, ""
	}
	// A saved start time belongs to an interrupted process; time between
	// processes is not charged to the active-time budget.
	s.RunningSince, s.Question = &at, ""
	return nil
}

func (s *State) applyBaselineChecked(data BaselineData) {
	s.mergeBaseline(data.Results)
	for _, id := range sortedKeys(data.Results) {
		s.logf("", "baseline %s: %s before the work", id, data.Results[id].Status)
	}
}

func (s *State) applyTaskStarted(data TaskStartedData) error {
	task, err := s.task(data.TaskID)
	if err != nil {
		return err
	}
	if data.CheckValid {
		task.CheckStatus = "valid"
	}
	task.Status, task.Attempts = TaskRunning, task.Attempts+1
	s.WorkerAttempts++
	return nil
}

func (s *State) applyTaskWorked(data TaskWorkedData) error {
	task, err := s.task(data.TaskID)
	if err != nil {
		return err
	}
	task.LastOutcome = Compact(data.Notes, 500)
	task.WorkerStatus, task.Stats, task.LastPass, task.Status = data.WorkerStatus, data.Stats, s.Pass, data.Status
	s.TokensUsed += BillableTokens(data.Stats)
	for _, discovery := range data.Discoveries {
		if value := Compact(discovery, 300); value != "" {
			s.note(EntryDiscovery, task.ID, task.ID+": "+value)
		}
	}
	s.logf(task.ID, "%s executor (%s): %s", task.ID, data.Result, Preview(task.LastOutcome, 160))
	return nil
}

func (s *State) applyTaskChecked(data TaskCheckedData) error {
	task, err := s.task(data.TaskID)
	if err != nil {
		return err
	}
	if data.CheckValid {
		task.CheckStatus = "valid"
	}
	task.LastCheck = data.Outcome.Reason
	if data.Ran {
		task.LastCheckOutput = data.Outcome.Tail
		task.CheckHistory = append(task.CheckHistory, TaskCheck{Attempt: task.Attempts, Passed: data.Outcome.Status == CheckPassed, Reason: data.Outcome.Status + ": " + data.Outcome.Reason})
	}
	if data.Outcome.Status == CheckFailed {
		task.LastFailureKey = OutcomeKey(data.Outcome)
	}
	task.Status = data.Status
	s.mergeFrozen(data.Frozen)
	s.mergeBaseline(data.Baseline)
	switch {
	case data.Outcome.Status == CheckPassed:
		s.logf(task.ID, "%s ok (att %d)", task.ID, task.Attempts)
	case data.Outcome.Status == CheckFailed && task.Status == TaskPending:
		s.logf(task.ID, "%s fail (att %d): %s", task.ID, task.Attempts, data.Outcome.Reason)
	case data.Outcome.Status == CheckFailed:
		s.logf(task.ID, "%s failed the same way twice: %s", task.ID, data.Outcome.Reason)
	default:
		s.logf(task.ID, "%s %s: %s", task.ID, data.Outcome.Status, data.Outcome.Reason)
	}
	return nil
}

func (s *State) applyVerificationFinished(data VerificationData) {
	s.Checks, s.PrevEvidenceFailures = data.Checks, data.PrevEvidenceFailures
	if len(data.Failures) > 0 {
		s.logf("", "verify: %s", Preview(SummarizeFailures(data.Failures), 200))
	}
}

func (s *State) applyReviewed(data ReviewedData, at time.Time) {
	review := data.Review
	s.Review, s.Verdict = &review, nil
	s.ReviewPass, s.ReviewedAt = s.Pass, &at
	s.TokensUsed += data.Tokens
	s.logf("", "review: %d findings (%d blocking) — %s", len(review.Findings), review.BlockingFindings(), Preview(review.Summary, 160))
}

func (s *State) applyJudged(data JudgedData) {
	verdict := data.Verdict
	s.Verdict = &verdict
	s.TokensUsed += data.Tokens
	s.Summary = Compact(DefaultString(verdict.Summary, FirstSentence(verdict.Reason)), 300)
	if s.AutoApprove && s.Review != nil && len(verdict.Decisions) > 0 {
		s.decideJudgement(*s.Review, verdict)
	}
	result := "gap"
	if verdict.Done {
		result = "done"
	}
	s.logf("", "judge: %s — %s", result, Preview(verdict.Reason, 200))
}

func (s *State) applyEscalated(data EscalatedData) {
	if data.Skipped != "" {
		s.decide(DecisionSkipped, data.Skipped, "replanned instead of asking you")
	}
	s.Repeated = RepeatedChecks(s.Failures, data.Failures)
	s.Failures, s.Suspect, s.FailuresPass = data.Failures, data.Suspect, s.Pass
	s.note(EntryFeedback, "", Compact(fmt.Sprintf("pass %d: %s", s.Pass, SummarizeFailures(data.Failures)), 500))
	if key := FailureKey(data.Failures); key == s.NoProgressKey {
		s.NoProgressPasses++
	} else {
		s.NoProgressKey, s.NoProgressPasses = key, 1
	}
	s.Stage = Replanning
}

func (s *State) applyReplanned(data PlanData) error {
	if data.Plan == nil {
		return fmt.Errorf("a replan needs a plan")
	}
	if data.Skipped != "" {
		s.decide(DecisionSkipped, data.Skipped, "replanned instead of asking you")
	}
	active := s.ActiveTaskIDs()
	if err := s.applyPlan(data); err != nil {
		return err
	}
	if s.AutoApprove {
		s.decide(DecisionPlan, fmt.Sprintf("Replanned to v%d: %s", s.PlanVersion, Preview(data.Plan.Summary, 200)), s.droppedTasks(active)...)
	}
	s.TokensUsed += data.Tokens
	s.Replans++
	s.Pass++
	s.Answer = ""
	s.Stage = Working
	return nil
}

func (s *State) applyPaused(data PausedData, at time.Time) {
	s.noteInvestigations(data.Investigations)
	s.TokensUsed += data.Tokens
	s.Question, s.TamperedEvidence, s.Blocked, s.PendingEvidence = data.Question, data.Tampered, data.Blocked, data.EvidenceChange
	s.QuestionFrom, s.QuestionTask = data.AskedBy, data.TaskID
	if data.Failures != nil {
		s.Failures, s.FailuresPass = data.Failures, s.Pass
	}
	s.PausedFrom, s.Stage = s.Stage, AwaitingInput
	s.stopClock(at)
	s.logf("", "paused: %s", Preview(data.Question, 160))
}

func (s *State) applyAnswered(data AnsweredData) error {
	if s.Question == "" {
		return fmt.Errorf("no question is pending")
	}
	if data.BudgetGranted {
		s.BudgetGrants++
		s.logf("", "user granted budget %d", s.BudgetGrants+1)
	}
	if data.Answer != "" || !data.BudgetGranted {
		s.note(EntryFeedback, "", Compact("User answered: "+Preview(s.Question, 200)+" → "+data.Answer, 500))
	}
	if len(s.TamperedEvidence) > 0 {
		s.mergeFrozen(data.Accepted)
		s.logf("", "user accepted evidence change: %s", joinComma(s.TamperedEvidence))
	}
	if data.KeptEvidence != "" {
		s.RejectedEvidence = append(s.RejectedEvidence, data.KeptEvidence)
		if s.PendingEvidence != nil {
			s.note(EntryFeedback, "", Compact("user kept the approved evidence and declined the change: "+s.PendingEvidence.Why, 500))
		}
	}
	s.Stage = s.answerStage()
	s.Answer, s.Question, s.TamperedEvidence, s.Blocked, s.PendingEvidence = data.Answer, "", nil, nil, nil
	s.QuestionFrom, s.QuestionTask = "", ""
	return nil
}

func (s *State) applyEditRequested(data EditData) error {
	edit := data.Edit
	if data.Models != nil {
		s.Models = s.Models.Override(*data.Models)
	}
	switch edit.Target {
	case EditPlan:
		if s.Stage != AwaitingApproval {
			return fmt.Errorf("a plan edit needs a plan awaiting approval")
		}
		s.PlanMode = EvidenceProposal
	case EditEvidence:
		if data.AutoAccepted != nil {
			s.decideEvidence(*data.AutoAccepted)
		}
		s.note(EntryFeedback, "", Compact("evidence change requested: "+edit.Text, 500))
		s.ExitReason, s.TamperedEvidence, s.PrevEvidenceFailures = "", nil, nil
		s.NoProgressKey, s.NoProgressPasses = "", 0
		s.PlanMode = EvidenceRevision
	default:
		return fmt.Errorf("unknown edit target %q", edit.Target)
	}
	s.PendingEdit, s.Question, s.PendingEvidence, s.Stage = &edit, "", nil, Planning
	return nil
}

func (s *State) applyRetryRequested(data RetryData) {
	if data.Models != nil {
		s.Models = s.Models.Override(*data.Models)
	}
	s.ExitReason, s.Question, s.Answer, s.PendingEdit, s.PendingEvidence = "", "", "", nil, nil
	s.Replans, s.WorkerAttempts, s.TokensUsed, s.ActiveTime, s.RunningSince, s.BudgetGrants = 0, 0, 0, 0, nil, 0
	s.Checks, s.NoProgressKey, s.NoProgressPasses = CheckTally{}, "", 0
	s.PrevEvidenceFailures, s.TamperedEvidence = nil, nil
	s.Pass++
	// A retry waits for approval, unless the goal runs unattended.
	switch {
	case data.Unattended:
		s.goUnattended("You retried the goal and switched it to --auto")
	case !s.Unattended || data.Attended:
		s.AutoApprove, s.Unattended = false, false
	}
	s.PlanMode = EvidenceLocked
	if data.Feedback != "" {
		s.note(EntryFeedback, "", Compact("retry requested: "+data.Feedback, 500))
		s.PlanMode = EvidenceRetry
	}
	if !s.Approved {
		// No plan was ever approved, so there is no evidence to lock: the
		// retry proposes evidence as the first plan would have.
		s.PlanMode = EvidenceProposal
	}
	s.Stage = Planning
}

// applyEnded handles every event that ends or suspends a run.
func (s *State) applyEnded(eventType string, data EndedData, at time.Time) {
	s.stopClock(at)
	s.ExitReason = Compact(data.Reason, 500)
	switch eventType {
	case EventCompleted:
		s.Stage, s.Failures, s.Suspect = Done, nil, nil
	case EventStalled:
		s.Stage = Stalled
	case EventBudgetExceeded:
		// The step it stopped in is where /goal:resume continues.
		s.PausedFrom, s.Stage = s.Stage, OverBudget
	case EventInterrupted:
		// A cancelled run keeps its step so Resume can continue it; an
		// interrupted first plan has nothing to continue.
		if s.Stage.Running() {
			s.PausedFrom, s.Stage = s.Stage, Interrupted
		} else {
			s.Stage, s.Question = Stopped, ""
		}
	default:
		s.Stage, s.Question = Stopped, ""
	}
}

// applyPlan replaces the unfinished tasks: active tasks missing from the
// plan are superseded; done and superseded tasks stay as history.
func (s *State) applyPlan(data PlanData) error {
	s.noteInvestigations(data.Investigations)
	for _, answer := range data.Defaults {
		s.note(EntryDiscovery, "", "default answer: "+answer)
		s.decide(DecisionDefault, "Answered a planner question with its default: "+answer)
	}
	s.Question = data.Question
	if data.Plan == nil {
		return nil
	}
	proposed := data.Plan.Tasks
	active := make(map[string]bool, len(proposed))
	for _, task := range proposed {
		if active[task.ID] {
			return fmt.Errorf("plan repeats task %s", task.ID)
		}
		if index := s.TaskIndex(task.ID); index >= 0 && s.Tasks[index].Status.Closed() {
			return fmt.Errorf("plan changes closed task %s", task.ID)
		}
		active[task.ID] = true
	}
	history := make([]Task, 0, len(s.Tasks)+len(proposed))
	for _, task := range s.Tasks {
		if active[task.ID] {
			continue
		}
		if !task.Status.Closed() {
			task.Status = TaskSuperseded
		}
		history = append(history, task)
	}
	s.Tasks = append(history, proposed...)
	s.PlanTasks = s.PlanTasks[:0:0]
	for _, task := range proposed {
		s.PlanTasks = append(s.PlanTasks, task.ID)
	}
	s.PlanVersion++
	s.PlanSummary = Compact(data.Plan.Summary, 800)
	if data.Plan.Evidence != nil {
		s.Evidence = *data.Plan.Evidence
	}
	return nil
}

func (s *State) task(id string) (*Task, error) {
	index := s.TaskIndex(id)
	if index < 0 {
		return nil, fmt.Errorf("unknown task %s", id)
	}
	return &s.Tasks[index], nil
}

// mergeFrozen records evidence file hashes by evidence ID.
func (s *State) mergeFrozen(frozen map[string]map[string]string) {
	for i := range s.Evidence.Items {
		item := &s.Evidence.Items[i]
		for rel, hash := range frozen[item.ID] {
			if item.Files == nil {
				item.Files = map[string]string{}
			}
			item.Files[rel] = hash
		}
	}
}

// mergeBaseline records what evidence checks did before the work.
func (s *State) mergeBaseline(results map[string]Baseline) {
	for i := range s.Evidence.Items {
		if result, ok := results[s.Evidence.Items[i].ID]; ok {
			s.Evidence.Items[i].Baseline = &result
		}
	}
}

func (s *State) stopClock(at time.Time) {
	if s.RunningSince != nil {
		if elapsed := at.Sub(*s.RunningSince); elapsed > 0 {
			s.ActiveTime += elapsed
		}
		s.RunningSince = nil
	}
}

func (s *State) note(kind EntryKind, taskID, text string) {
	s.Journal = append(s.Journal, Entry{Kind: kind, Pass: s.Pass, TaskID: taskID, Text: text})
}

func (s *State) logf(taskID, format string, args ...any) {
	s.note(EntryLog, taskID, fmt.Sprintf("c%d ", s.Pass)+fmt.Sprintf(format, args...))
}

func joinComma(values []string) string {
	out := ""
	for i, value := range values {
		if i > 0 {
			out += ", "
		}
		out += value
	}
	return out
}
