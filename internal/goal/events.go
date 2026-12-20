package goal

import (
	"github.com/makkalot/caretz/internal/tasks"
	"github.com/makkalot/caretz/lib/eventing"
)

// Event payloads. Each records a decision the engine already made, so Apply
// is deterministic and never reads the workspace or calls a model.

type CreatedData struct {
	SessionID   string `json:"session_id"`
	Adapter     string `json:"adapter"`
	AutoApprove bool   `json:"auto_approve,omitempty"`
	// Unattended (--auto) also accepts the planner's evidence changes and
	// does not stop for checks that keep failing; it implies AutoApprove.
	Unattended   bool              `json:"unattended,omitempty"`
	Models       Models            `json:"models,omitempty"`
	BaseRevision string            `json:"base_revision,omitempty"`
	StartDirty   map[string]string `json:"start_dirty,omitempty"`
	References   []Reference       `json:"references,omitempty"`
}

// PlanData is a planning result. Plan is nil when the planner only asked a
// question about the current plan.
type PlanData struct {
	Plan *PlanBody `json:"plan,omitempty"`
	// Question asks the user; with a plan awaiting approval it is attached
	// to the proposal, otherwise the goal waits for an answer.
	Question string `json:"question,omitempty"`
	// Defaults are planner questions answered by their defaults (--yes).
	Defaults []string `json:"defaults,omitempty"`
	// Tokens is what the planner spent.
	Tokens int64 `json:"tokens,omitempty"`
	// EvidenceChange is a proposal to change locked evidence; the goal
	// pauses for the user's decision instead of applying a plan.
	EvidenceChange *EvidenceChange `json:"evidence_change,omitempty"`
	// Skipped is the question an unattended goal did not stop to ask
	// before this replan.
	Skipped string `json:"skipped,omitempty"`
	// Investigations are what the planner asked and learned while planning.
	Investigations []Investigation `json:"investigations,omitempty"`
}

type PlanBody struct {
	// Tasks is the complete ordered list of unfinished tasks, with harness
	// IDs. Active tasks missing from it are superseded.
	Tasks    []Task    `json:"tasks"`
	Evidence *Evidence `json:"evidence,omitempty"`
	Summary  string    `json:"summary,omitempty"`
}

// RunStartedData freezes evidence files that exist now (see Freeze).
type RunStartedData struct {
	Frozen map[string]map[string]string `json:"frozen,omitempty"`
	// BudgetGranted resumes a goal that ended over budget with another
	// budget, where it stopped.
	BudgetGranted bool `json:"budget_granted,omitempty"`
}

// BaselineData records evidence checks run before the work, by evidence ID.
type BaselineData struct {
	Results map[string]Baseline `json:"results"`
}

type TaskStartedData struct {
	TaskID     string `json:"task_id"`
	CheckValid bool   `json:"check_valid,omitempty"`
}

type TaskWorkedData struct {
	TaskID       string       `json:"task_id"`
	Result       string       `json:"result"`
	Notes        string       `json:"notes,omitempty"`
	Discoveries  []string     `json:"discoveries,omitempty"`
	WorkerStatus string       `json:"worker_status,omitempty"`
	Status       TaskStatus   `json:"status"`
	Stats        *tasks.Stats `json:"stats,omitempty"`
}

type TaskCheckedData struct {
	TaskID  string       `json:"task_id"`
	Status  TaskStatus   `json:"status"`
	Outcome CheckOutcome `json:"outcome"`
	// Ran is false when the check could not run at all.
	Ran        bool                         `json:"ran,omitempty"`
	CheckValid bool                         `json:"check_valid,omitempty"`
	Frozen     map[string]map[string]string `json:"frozen,omitempty"`
	// Baseline holds the evidence a check task wrote, run before the work.
	Baseline map[string]Baseline `json:"baseline,omitempty"`
}

type VerificationData struct {
	Checks               CheckTally `json:"checks"`
	Failures             []Failure  `json:"failures,omitempty"`
	EnvBlocked           []Failure  `json:"env_blocked,omitempty"`
	PrevEvidenceFailures []string   `json:"prev_evidence_failures,omitempty"`
}

type ReviewedData struct {
	Review Review `json:"review"`
	Tokens int64  `json:"tokens,omitempty"`
}

type JudgedData struct {
	Verdict Verdict `json:"verdict"`
	Tokens  int64   `json:"tokens,omitempty"`
}

type EscalatedData struct {
	Failures []Failure `json:"failures"`
	// Suspect lists passing checks whose output reports a failure, when
	// verification stopped before the reviewer and judge could weigh them.
	Suspect []Failure `json:"suspect,omitempty"`
	// Skipped is the question an unattended goal did not stop to ask,
	// replanning instead.
	Skipped string `json:"skipped,omitempty"`
}

type PausedData struct {
	Question string `json:"question"`
	// AskedBy is who asks: AskerPlanner, AskerWorker or AskerHarness.
	// TaskID is the task whose worker asked.
	AskedBy  string    `json:"asked_by,omitempty"`
	TaskID   string    `json:"task_id,omitempty"`
	Tampered []string  `json:"tampered,omitempty"`
	Failures []Failure `json:"failures,omitempty"`
	// Blocked holds checks the sandbox refused, with their output, when
	// that is why the goal paused.
	Blocked []Failure `json:"blocked,omitempty"`
	// EvidenceChange is the planner's proposal the user decides on.
	EvidenceChange *EvidenceChange `json:"evidence_change,omitempty"`
	// Tokens and Investigations are what the planner spent and learned when
	// it asks instead of returning a plan.
	Tokens         int64           `json:"tokens,omitempty"`
	Investigations []Investigation `json:"investigations,omitempty"`
}

type AnsweredData struct {
	Answer string `json:"answer"`
	// Accepted refreezes evidence the user accepted after it changed.
	Accepted map[string]map[string]string `json:"accepted,omitempty"`
	// KeptEvidence is the key of an evidence change the user declined.
	KeptEvidence string `json:"kept_evidence,omitempty"`
	// BudgetGranted is the user's yes to another budget after the goal ran
	// out of one.
	BudgetGranted bool `json:"budget_granted,omitempty"`
}

type EditData struct {
	Edit   Edit    `json:"edit"`
	Models *Models `json:"models,omitempty"`
	// AutoAccepted is the planner's evidence change an unattended goal
	// accepted without the user.
	AutoAccepted *EvidenceChange `json:"auto_accepted,omitempty"`
}

type ApprovedData struct {
	Models *Models `json:"models,omitempty"`
	// Auto says why the goal approved the plan itself; empty when the user
	// approved it.
	Auto string `json:"auto,omitempty"`
	// Unattended switches the goal to --auto from this approval on.
	Unattended bool `json:"unattended,omitempty"`
}

type RetryData struct {
	Reason string `json:"reason,omitempty"`
	// Feedback is what the user asked the retry to do differently.
	Feedback string  `json:"feedback,omitempty"`
	Models   *Models `json:"models,omitempty"`
	// Attended ends an unattended goal: the retried plan waits for approval.
	Attended bool `json:"attended,omitempty"`
	// Unattended switches the goal to --auto from this retry on.
	Unattended bool `json:"unattended,omitempty"`
}

type EndedData struct {
	Reason string `json:"reason"`
}

// Event types. They live in lib/eventing so the session log recognizes them.
const (
	EventCreated              = eventing.GoalCreated
	EventPlanCreated          = eventing.GoalPlanCreated
	EventApproved             = eventing.GoalApproved
	EventRunStarted           = eventing.GoalRunStarted
	EventBaselineChecked      = eventing.GoalBaselineChecked
	EventTaskStarted          = eventing.GoalTaskStarted
	EventTaskWorked           = eventing.GoalTaskCompleted
	EventTaskChecked          = eventing.GoalTaskChecked
	EventVerificationStarted  = eventing.GoalVerificationStarted
	EventVerificationFinished = eventing.GoalVerificationCompleted
	EventReviewed             = eventing.GoalReviewed
	EventJudged               = eventing.GoalJudged
	EventEscalated            = eventing.GoalEscalated
	EventReplanned            = eventing.GoalReplanCreated
	EventPaused               = eventing.GoalPaused
	EventAnswered             = eventing.GoalAnswered
	EventEditRequested        = eventing.GoalEditRequested
	EventRetryRequested       = eventing.GoalRetryRequested
	EventInterrupted          = eventing.GoalInterrupted
	EventCompleted            = eventing.GoalCompleted
	EventStopped              = eventing.GoalStopped
	EventStalled              = eventing.GoalStalled
	EventBudgetExceeded       = eventing.GoalBudgetExceeded
)
