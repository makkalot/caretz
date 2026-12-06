package goal

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// EvidenceChange is the planner's proposal to change approved evidence it
// may not change itself. Only the user decides on it: accepting runs it as
// an evidence revision, keeping the evidence makes the planner work within
// it and stops the same proposal from coming back.
type EvidenceChange struct {
	// Why the approved evidence is wrong, with proof such as the check's
	// output or the line of the specification it contradicts.
	Why string `json:"why"`
	// StillProves is what the goal's evidence proves after the change.
	StillProves string `json:"still_proves"`
	// Gaps is what it no longer proves, if anything.
	Gaps string `json:"gaps,omitempty"`
	// Evidence is the complete revised evidence list.
	Evidence []EvidenceItem `json:"evidence"`
}

// Key identifies a proposal by the checks it asks for, so a proposal the user
// kept the evidence against is recognised when it comes back reworded.
func (c EvidenceChange) Key() string {
	parts := make([]string, 0, len(c.Evidence))
	for _, item := range c.Evidence {
		parts = append(parts, item.ID+"="+item.Check.Key())
	}
	sort.Strings(parts)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\n"))))
}

// Answers to an evidence change. Any other answer is the user's own change.
const (
	EvidenceAccept = "accept"
	EvidenceKeep   = "keep"
)

// EvidenceDecision reads an answer to an evidence change: accept, keep, or
// "" for the user's own change.
func EvidenceDecision(answer string) string {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(answer), ".!\"'`")) {
	case "accept", "accept it", "yes", "a":
		return EvidenceAccept
	case "keep", "keep it", "keep the evidence", "no", "k":
		return EvidenceKeep
	}
	return ""
}

// ValidateEvidenceChange checks a proposal before the user sees it: it needs
// a reason, a failing evidence check to justify it, runnable checks, and it
// must not be a change the user already declined.
func ValidateEvidenceChange(ctx context.Context, validator CheckValidator, state State, change EvidenceChange) error {
	if strings.TrimSpace(change.Why) == "" || strings.TrimSpace(change.StillProves) == "" {
		return fmt.Errorf("evidence_change needs why (with proof) and still_proves")
	}
	if len(change.Evidence) == 0 {
		return fmt.Errorf("evidence_change.evidence must be the complete revised evidence list")
	}
	if len(state.EvidenceFailureIDs(evidenceFailures(state))) == 0 {
		return fmt.Errorf("evidence_change is only for approved evidence that fails; no evidence check is failing, so plan tasks instead")
	}
	if Contains(state.RejectedEvidence, change.Key()) {
		return fmt.Errorf("the user already kept the approved evidence against this change; plan within the evidence, or set needs_human to ask a question")
	}
	seen := map[string]bool{}
	for index, item := range change.Evidence {
		name := DefaultString(item.ID, fmt.Sprintf("evidence[%d]", index))
		if strings.TrimSpace(item.ID) == "" || seen[item.ID] {
			return fmt.Errorf("evidence_change: %s needs a unique id", name)
		}
		seen[item.ID] = true
		if _, err := item.Check.Command(); err != nil {
			return fmt.Errorf("evidence_change %s: %w", name, err)
		}
		if err := validateExpect("evidence_change "+name, item.Expect); err != nil {
			return err
		}
		// A check task written after the user accepts may create it.
		if item.Status == "missing" {
			continue
		}
		if err := validator.Validate(ctx, item.Check); err != nil {
			return fmt.Errorf("evidence_change %s `%s` cannot run (%v); set status \"missing\" if a check task must write it", name, item.Check.Label(), err)
		}
	}
	return nil
}

// evidenceFailures keeps the failures of approved evidence items.
func evidenceFailures(state State) []Failure {
	ids := map[string]bool{}
	for _, item := range state.Evidence.Items {
		ids[item.ID] = true
	}
	var failures []Failure
	for _, failure := range state.Failures {
		if ids[failure.Source] {
			failures = append(failures, failure)
		}
	}
	return failures
}

// narrowingFlag matches options that run only part of a test suite.
var narrowingFlag = regexp.MustCompile(`(^|\s)'?(-run|-skip|-k|--filter|--grep|-t|--testNamePattern|-m)'?(\s|=|$)`)

// EvidenceChangeLines describes the change item by item, marking each part
// that could weaken what the evidence proves.
func EvidenceChangeLines(current []EvidenceItem, proposed []EvidenceItem) []string {
	old := map[string]EvidenceItem{}
	for _, item := range current {
		old[item.ID] = item
	}
	var lines []string
	kept := map[string]bool{}
	for _, item := range proposed {
		before, ok := old[item.ID]
		switch {
		case !ok:
			lines = append(lines, fmt.Sprintf("+ adds %s `%s`: %s", item.ID, item.Check.Label(), item.Covers))
		case before.Check.Key() != item.Check.Key() || before.Check.TimeoutSeconds != item.Check.TimeoutSeconds:
			line := fmt.Sprintf("~ changes %s: `%s` → `%s`", item.ID, before.Check.Label(), item.Check.Label())
			if warning := weakerCheck(before.Check, item.Check); warning != "" {
				line += " — WEAKER: " + warning
			}
			lines = append(lines, line)
		case before.Expect != item.Expect:
			lines = append(lines, fmt.Sprintf("~ changes how %s should end before the work: %s → %s", item.ID, DefaultString(before.Expect, "unset"), item.Expect))
		case before.Covers != item.Covers:
			lines = append(lines, fmt.Sprintf("~ rewords what %s covers: %s", item.ID, item.Covers))
		}
		kept[item.ID] = true
	}
	for _, item := range current {
		if !kept[item.ID] {
			lines = append(lines, fmt.Sprintf("- removes %s `%s` — WEAKER: drops a check (it covered: %s)", item.ID, item.Check.Label(), item.Covers))
		}
	}
	return lines
}

// weakerCheck explains how a changed check may prove less than before.
func weakerCheck(before, after Check) string {
	var reasons []string
	oldCommand, _ := before.Command()
	newCommand, _ := after.Command()
	if narrowingFlag.MatchString(newCommand) && !narrowingFlag.MatchString(oldCommand) {
		reasons = append(reasons, "runs only part of the tests")
	}
	if after.TimeoutSeconds > before.TimeoutSeconds && before.TimeoutSeconds > 0 {
		reasons = append(reasons, fmt.Sprintf("allows %ds instead of %ds", after.TimeoutSeconds, before.TimeoutSeconds))
	}
	if before.ScriptKey() != after.ScriptKey() && firstWord(before.Label()) != firstWord(after.Label()) {
		reasons = append(reasons, "runs a different command")
	}
	return strings.Join(reasons, "; ")
}

func firstWord(value string) string {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// EvidenceChangeQuestion is the pause question for a proposed change, with
// the answers each client can give as text.
func EvidenceChangeQuestion(state State, change EvidenceChange) string {
	var b strings.Builder
	b.WriteString("The planner proposes changing the approved evidence, which it may not do on its own.\n")
	b.WriteString("Why the evidence is wrong: " + change.Why + "\n")
	b.WriteString("What the new evidence proves: " + change.StillProves + "\n")
	if strings.TrimSpace(change.Gaps) != "" {
		b.WriteString("What it no longer proves: " + change.Gaps + "\n")
	}
	b.WriteString("Changes:\n")
	for _, line := range EvidenceChangeLines(state.Evidence.Items, change.Evidence) {
		b.WriteString("  " + line + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// AcceptedEvidenceText is the evidence revision an accepted change runs: the
// planner must return exactly the accepted evidence.
func AcceptedEvidenceText(change EvidenceChange) string {
	var b strings.Builder
	b.WriteString("The planner's evidence change was accepted. Return exactly this evidence, and add the check tasks that write any item with status \"missing\" (set its written_by).\n")
	b.WriteString("Why: " + change.Why + "\n")
	for _, item := range change.Evidence {
		fmt.Fprintf(&b, "- %s `%s` covers: %s", item.ID, item.Check.Label(), item.Covers)
		if item.Status != "" {
			b.WriteString(" (status " + item.Status + ")")
		}
		if item.Expect != "" {
			b.WriteString(" (expect " + item.Expect + ")")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// SameEvidenceChecks reports whether two evidence lists run the same checks
// under the same IDs.
func SameEvidenceChecks(a, b []EvidenceItem) bool {
	return EvidenceChange{Evidence: a}.Key() == EvidenceChange{Evidence: b}.Key()
}
