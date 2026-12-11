package goal

import (
	"fmt"
	"strings"
)

// MaxAutoEvidenceChanges caps the evidence changes an unattended goal
// accepts on its own; the next one waits for the user.
const MaxAutoEvidenceChanges = 3

// DecisionKind says what a goal decided without the user.
type DecisionKind string

const (
	// DecisionPlan is a plan the goal approved itself, or a replan.
	DecisionPlan DecisionKind = "plan"
	// DecisionDefault is a planner question answered with its default.
	DecisionDefault DecisionKind = "default"
	// DecisionEvidence is a planner evidence change accepted without the user.
	DecisionEvidence DecisionKind = "evidence"
	// DecisionSkipped is a question the goal did not stop to ask.
	DecisionSkipped DecisionKind = "skipped"
	// DecisionJudge is the judge accepting or dismissing review findings.
	DecisionJudge DecisionKind = "judge"
	// DecisionMode marks where the user switched the goal to --auto; the
	// decisions after it were made without them.
	DecisionMode DecisionKind = "mode"
)

// Decision is one thing a goal decided without the user. The reducer records
// it from the event that made the decision, so the report cannot drift from
// what happened.
type Decision struct {
	Pass    int          `json:"pass"`
	Kind    DecisionKind `json:"kind"`
	Summary string       `json:"summary"`
	Details []string     `json:"details,omitempty"`
	// Weaker marks an evidence change that may prove less than before.
	Weaker bool `json:"weaker,omitempty"`
}

func (s *State) decide(kind DecisionKind, summary string, details ...string) {
	s.Decisions = append(s.Decisions, Decision{Pass: s.Pass, Kind: kind, Summary: Compact(summary, 500), Details: details})
}

// goUnattended switches a running goal to --auto and marks where in the
// report that happened.
func (s *State) goUnattended(summary string) {
	if !s.Unattended {
		s.decide(DecisionMode, summary)
	}
	s.AutoApprove, s.Unattended = true, true
}

// decideEvidence records an evidence change accepted without the user,
// against the evidence it replaces.
func (s *State) decideEvidence(change EvidenceChange) {
	details := []string{"why: " + change.Why, "still proves: " + change.StillProves}
	weaker := strings.TrimSpace(change.Gaps) != ""
	if weaker {
		details = append(details, "no longer proves: "+change.Gaps)
	}
	for _, line := range EvidenceChangeLines(s.Evidence.Items, change.Evidence) {
		details = append(details, line)
		weaker = weaker || strings.Contains(line, "WEAKER")
	}
	s.decide(DecisionEvidence, "Accepted the planner's evidence change", details...)
	s.Decisions[len(s.Decisions)-1].Weaker = weaker
}

// decideJudgement records the judge's decision on each review finding: an
// accepted one becomes work, a dismissed one is dropped, both unseen by the
// user.
func (s *State) decideJudgement(review Review, verdict Verdict) {
	accepted, dismissed := 0, 0
	var details []string
	for _, decision := range verdict.Decisions {
		if decision.Index < 1 || decision.Index > len(review.Findings) {
			continue
		}
		finding := review.Findings[decision.Index-1]
		what := finding.Severity
		if status := finding.ProofStatus(); status != "" {
			what += ", proof " + status
		}
		line := fmt.Sprintf("F%d [%s] %s %sed: %s", decision.Index, what, finding.Location(), decision.Decision, Preview(finding.Problem, 160))
		if decision.Decision == "accept" {
			accepted++
		} else {
			dismissed++
			line += " — why: " + Preview(decision.Reason, 200)
		}
		details = append(details, line)
	}
	if len(details) == 0 {
		return
	}
	outcome := "not done"
	if verdict.Done {
		outcome = "done"
	}
	s.decide(DecisionJudge, fmt.Sprintf("Judged the review: %d accepted, %d dismissed; goal %s", accepted, dismissed, outcome), details...)
}

// droppedTasks lists the tasks of active (IDs active before a replan) that
// the replan superseded.
func (s State) droppedTasks(active []string) []string {
	var dropped []string
	for _, id := range active {
		if index := s.TaskIndex(id); index >= 0 && s.Tasks[index].Status == TaskSuperseded {
			dropped = append(dropped, fmt.Sprintf("dropped %s: %s", s.ShortTaskID(id), s.Tasks[index].Title))
		}
	}
	return dropped
}

// autoFlag names the flag that let the goal decide on its own.
func (s State) autoFlag() string {
	if s.Unattended {
		return "--auto"
	}
	return "--yes"
}

// AutoEvidenceChanges counts the evidence changes accepted without the user.
func (s State) AutoEvidenceChanges() (changes, weaker int) {
	for _, decision := range s.Decisions {
		if decision.Kind == DecisionEvidence {
			changes++
			if decision.Weaker {
				weaker++
			}
		}
	}
	return changes, weaker
}

// AutoAcceptsEvidence reports whether the goal accepts the pending evidence
// change itself: it runs unattended and is under MaxAutoEvidenceChanges.
func (s State) AutoAcceptsEvidence() bool {
	changes, _ := s.AutoEvidenceChanges()
	return s.Unattended && s.PendingEvidence != nil && changes < MaxAutoEvidenceChanges
}

// EvidenceDrift lists how the current evidence differs from the evidence of
// the first approved plan, with possibly weaker changes marked.
func (s State) EvidenceDrift() []string {
	if s.StartEvidence == nil {
		return nil
	}
	return EvidenceChangeLines(s.StartEvidence, s.Evidence.Items)
}

// DecisionSummary is one line on what the goal decided without the user, or
// "" when it decided nothing.
func DecisionSummary(state State) string {
	count := 0
	for _, decision := range state.Decisions {
		if decision.Kind != DecisionMode {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	line := fmt.Sprintf("Decided without you: %d", count)
	if changes, weaker := state.AutoEvidenceChanges(); changes > 0 {
		line += fmt.Sprintf(" (%d evidence %s", changes, plural(changes, "change", "changes"))
		if weaker > 0 {
			line += fmt.Sprintf(", %d WEAKER", weaker)
		}
		line += ")"
	}
	return line + " — /goal:report"
}

// DecisionReport lists every decision the goal made without the user and how
// the evidence moved since the first approved plan. It is "" when the goal
// decided nothing on its own.
func DecisionReport(state State) string {
	if len(state.Decisions) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "### Decided without you (%s)\n\n", state.autoFlag())
	for _, decision := range state.Decisions {
		label := string(decision.Kind)
		switch decision.Kind {
		case DecisionSkipped:
			label = "did not ask"
		case DecisionMode:
			label = "switched"
		}
		fmt.Fprintf(&b, "- pass %d · %s: %s", decision.Pass, label, decision.Summary)
		if decision.Weaker {
			b.WriteString(" — WEAKER")
		}
		b.WriteByte('\n')
		for _, detail := range decision.Details {
			fmt.Fprintf(&b, "  - %s\n", detail)
		}
	}
	if drift := state.EvidenceDrift(); len(drift) > 0 {
		b.WriteString("\n**Evidence now vs. the first approved plan**\n\n")
		for _, line := range drift {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	} else if state.StartEvidence != nil {
		b.WriteString("\nThe evidence is the same as in the first approved plan.\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// CompletionReport is the DecisionReport shown when a goal ends: the last
// judgement keeps its summary but not its per-finding lines, which the
// completion message already lists as review notes. /goal:report keeps them.
func CompletionReport(state State) string {
	decisions := append([]Decision(nil), state.Decisions...)
	for i := len(decisions) - 1; i >= 0; i-- {
		if decisions[i].Kind == DecisionJudge {
			decisions[i].Details = nil
			break
		}
	}
	state.Decisions = decisions
	return DecisionReport(state)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
