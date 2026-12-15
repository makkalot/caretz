package goal

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Journal views are capped when rendered; the event log keeps everything.
const (
	ViewLog         = 80
	ViewFeedback    = 20
	ViewDiscoveries = 40
	// ViewInvestigations also caps the answers a planner prompt shows.
	ViewInvestigations = 20
)

// RenderMarkdown renders state.md, the human-readable view of the goal.
func RenderMarkdown(state State, limits Limits, now time.Time) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Goal %s\n%s\n\nstage: %s   pass: %d   plan: v%d   evidence: v%d   workers: %d   budget: %s\nmodels: %s\n\n# Evidence\n", state.ShortID(), state.Goal, state.Stage, state.Pass, state.PlanVersion, state.Evidence.Version, state.WorkerAttempts, BudgetLine(state, limits, now), state.Models.Line())
	for _, criterion := range state.Evidence.Criteria {
		fmt.Fprintf(&b, "- criterion: %s\n", criterion)
	}
	for _, item := range state.Evidence.Items {
		fmt.Fprintf(&b, "- %s `%s` [%s] covers: %s", item.ID, item.Check.Label(), item.Status, item.Covers)
		if item.Gaps != "" {
			fmt.Fprintf(&b, "; gaps: %s", item.Gaps)
		}
		if item.Check.WrittenBy != "" {
			fmt.Fprintf(&b, "; created by: %s", item.Check.WrittenBy)
		}
		if item.Expect != "" {
			fmt.Fprintf(&b, "; expect before the work: %s", item.Expect)
		}
		if item.Baseline != nil {
			fmt.Fprintf(&b, "; before the work: %s", item.Baseline.Status)
		}
		b.WriteByte('\n')
		for _, rel := range sortedKeys(item.Files) {
			fmt.Fprintf(&b, "  - frozen: %s %s\n", rel, shortHash(item.Files[rel]))
		}
	}
	if len(state.References) > 0 {
		b.WriteString("\n# References\n")
		for _, reference := range state.References {
			status := reference.Source
			if reference.Content == "" {
				status = "not fetched: " + reference.Error
			}
			fmt.Fprintf(&b, "- %s (%s)\n", reference.URL, status)
			if title, _, _ := strings.Cut(reference.Content, "\n"); title != "" {
				fmt.Fprintf(&b, "  - %s\n", Preview(title, 200))
			}
		}
	}
	fmt.Fprintf(&b, "\n# Plan v%d\n%s\n", state.PlanVersion, DefaultString(state.PlanSummary, "No plan yet."))
	b.WriteString("\n# Tasks\n")
	for _, task := range state.Tasks {
		if !task.Status.Closed() {
			renderTask(&b, task)
		}
	}
	b.WriteString("\n# Task history\n")
	for _, task := range state.Tasks {
		if task.Status.Closed() {
			renderTask(&b, task)
		}
	}
	if state.Review != nil {
		b.WriteString("\n# Review\n")
		b.WriteString(FormatReview(*state.Review))
		if state.Verdict != nil {
			for _, decision := range state.Verdict.Decisions {
				fmt.Fprintf(&b, "- judge on F%d: %s", decision.Index, decision.Decision)
				if decision.Reason != "" {
					fmt.Fprintf(&b, " — %s", decision.Reason)
				}
				b.WriteByte('\n')
			}
			decision := "not done"
			if state.Verdict.Done {
				decision = "done"
			}
			fmt.Fprintf(&b, "- judge: %s — %s\n", decision, state.Verdict.Reason)
			for _, gap := range state.Verdict.Gaps {
				fmt.Fprintf(&b, "- judge gap: %s\n", gap)
			}
		}
	}
	if len(state.Failures) > 0 {
		b.WriteString("\n# Open failures\n")
		for _, failure := range state.Failures {
			fmt.Fprintf(&b, "- %s [%s] %s — %s\n", failure.Source, failure.Status, failure.Check, failure.Reason)
		}
	}
	for _, section := range []struct {
		title string
		kind  EntryKind
		limit int
	}{{"Feedback", EntryFeedback, ViewFeedback}, {"Discoveries", EntryDiscovery, ViewDiscoveries}, {"Investigations", EntryInvestigation, ViewInvestigations}, {"Log", EntryLog, ViewLog}} {
		fmt.Fprintf(&b, "\n# %s\n", section.title)
		for _, line := range state.Entries(section.kind, section.limit) {
			fmt.Fprintf(&b, "- %s\n", line)
		}
	}
	if report := DecisionReport(state); report != "" {
		fmt.Fprintf(&b, "\n%s\n", strings.Replace(report, "### ", "# ", 1))
	}
	if state.Question != "" {
		fmt.Fprintf(&b, "\n# Pending question\n%s\n\n%s\n", QuestionRouteLines(state), state.Question)
	}
	if state.Answer != "" {
		fmt.Fprintf(&b, "\n# Latest user answer\n%s\n", state.Answer)
	}
	if state.ExitReason != "" {
		fmt.Fprintf(&b, "\n# Exit\n%s — %s\n", state.Stage, state.ExitReason)
	}
	return b.String()
}

func renderTask(b *strings.Builder, task Task) {
	kind := ""
	if task.Kind == KindCheck {
		kind = " {check task}"
	}
	mark := " "
	if task.Status == TaskDone {
		mark = "x"
	}
	fmt.Fprintf(b, "- [%s] %s %s%s (status: %s, attempts: %d)\n", mark, task.ID, task.Title, kind, task.Status, task.Attempts)
	fmt.Fprintf(b, "  - next action: %s\n", task.NextAction)
	if len(task.DependsOn) > 0 {
		fmt.Fprintf(b, "  - depends on: %s\n", strings.Join(task.DependsOn, ", "))
	}
	for _, criterion := range task.Validation {
		fmt.Fprintf(b, "  - criterion: %s\n", criterion)
	}
	if !task.Check.Empty() {
		fmt.Fprintf(b, "  - check: `%s`", task.Check.Label())
		if task.CheckStatus != "" {
			fmt.Fprintf(b, " [%s]", task.CheckStatus)
		}
		b.WriteByte('\n')
	}
	if task.LastOutcome != "" {
		fmt.Fprintf(b, "  - last outcome: %s\n", task.LastOutcome)
	}
	if task.LastCheck != "" {
		fmt.Fprintf(b, "  - last check: %s\n", task.LastCheck)
	}
	for _, check := range task.CheckHistory {
		result := "fail"
		if check.Passed {
			result = "pass"
		}
		fmt.Fprintf(b, "  - attempt %d: %s — %s\n", check.Attempt, result, check.Reason)
	}
}

// TaskLog renders tasks/<id>.log: the worker outcome and every check.
func TaskLog(task Task) string {
	var b strings.Builder
	if task.LastOutcome != "" {
		fmt.Fprintf(&b, "executor: %s\n", task.LastOutcome)
	}
	for _, check := range task.CheckHistory {
		status := "failed"
		if check.Passed {
			status = "passed"
		}
		fmt.Fprintf(&b, "attempt %d %s: %s\n", check.Attempt, status, check.Reason)
	}
	if task.LastCheckOutput != "" {
		fmt.Fprintf(&b, "last check output:\n%s\n", task.LastCheckOutput)
	}
	return b.String()
}

func FormatEvidence(evidence Evidence) string {
	var lines []string
	for _, item := range evidence.Items {
		line := fmt.Sprintf("%s: %s; covers: %s; gaps: %s", item.ID, item.Check.Label(), item.Covers, item.Gaps)
		if note := baselineNote(item); note != "" {
			line += "; " + note
		}
		lines = append(lines, line)
	}
	for _, criterion := range evidence.Criteria {
		lines = append(lines, "Criterion: "+criterion)
	}
	return strings.Join(lines, "\n")
}

// FormatReview renders the reviewer's report.
func FormatReview(review Review) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Summary: %s\nCriteria:\n", DefaultString(review.Summary, "(none)"))
	for _, item := range review.Criteria {
		fmt.Fprintf(&b, "- [%s] %s", item.Status, item.Criterion)
		if len(item.Evidence) > 0 {
			fmt.Fprintf(&b, " (%s)", strings.Join(item.Evidence, ", "))
		}
		b.WriteByte('\n')
	}
	b.WriteString("Findings:\n")
	if len(review.Findings) == 0 {
		b.WriteString("- none\n")
	}
	for i, finding := range review.Findings {
		fmt.Fprintf(&b, "- F%d [%s] %s: %s", i+1, finding.Severity, finding.Location(), finding.Problem)
		if finding.Fix != "" {
			fmt.Fprintf(&b, " — fix: %s", finding.Fix)
		}
		b.WriteByte('\n')
		if proof := finding.Proof; proof != nil {
			fmt.Fprintf(&b, "  proof: %s", proof.Status)
			if finding.Blocking() {
				b.WriteString(" (blocking)")
			} else if finding.Claimed() {
				b.WriteString(" (not blocking: only a confirmed proof blocks)")
			}
			if proof.Kind != "" {
				fmt.Fprintf(&b, "; %s proof, command: %s", proof.Kind, proof.Command)
			}
			if proof.Reason != "" {
				fmt.Fprintf(&b, "; %s", proof.Reason)
			}
			b.WriteByte('\n')
			if proof.Explanation != "" {
				fmt.Fprintf(&b, "  prover: %s\n", Compact(proof.Explanation, 400))
			}
			if proof.Status == ProofConfirmed && len(proof.Files) > 0 {
				fmt.Fprintf(&b, "  proof changes: %s\n", strings.Join(proof.Files, ", "))
			}
			if proof.Tail != "" {
				fmt.Fprintf(&b, "  harness output (tail):\n%s\n", indentLines(proof.Tail, "    "))
			}
		}
	}
	return b.String()
}

func indentLines(text, prefix string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

// ReviewNotes lists the non-blocking notes of a finished goal: findings the
// judge dismissed and minor findings.
func ReviewNotes(review *Review, verdict *Verdict) []string {
	if review == nil {
		return nil
	}
	var notes []string
	for i, finding := range review.Findings {
		var decision FindingDecision
		if verdict != nil {
			decision, _ = verdict.Decision(i + 1)
		}
		switch {
		case decision.Decision == "dismiss":
			what := finding.Severity
			if status := finding.ProofStatus(); status != "" {
				what += ", proof " + status
			}
			notes = append(notes, fmt.Sprintf("F%d [%s, dismissed: %s] %s: %s", i+1, what, Preview(decision.Reason, 120), finding.Location(), Preview(finding.Problem, 160)))
		case finding.Severity == "minor":
			notes = append(notes, fmt.Sprintf("F%d [minor] %s: %s", i+1, finding.Location(), Preview(finding.Problem, 160)))
		case !finding.Blocking():
			notes = append(notes, fmt.Sprintf("F%d [%s, %s] %s: %s", i+1, finding.Severity, DefaultString(finding.ProofStatus(), "unproven"), finding.Location(), Preview(finding.Problem, 160)))
		}
	}
	return notes
}

// ReviewProgress shows what the reviewer concluded: each criterion and each
// finding, one line apiece, marked for the progress renderer.
func ReviewProgress(review Review) string {
	var b strings.Builder
	fmt.Fprintf(&b, "goal review: %d findings (%d blocking) — %s", len(review.Findings), review.BlockingFindings(), Preview(review.Summary, 160))
	for _, item := range review.Criteria {
		mark := "?"
		switch item.Status {
		case "met":
			mark = "✓"
		case "unmet":
			mark = "✗"
		}
		fmt.Fprintf(&b, "\n  %s %s: %s", mark, item.Status, Preview(item.Criterion, 140))
	}
	for i, finding := range review.Findings {
		mark := "•"
		if finding.Blocking() {
			mark = "✗"
		}
		severity := finding.Severity
		if status := finding.ProofStatus(); status != "" {
			severity += ", " + status
		}
		fmt.Fprintf(&b, "\n  %s F%d %s %s — %s", mark, i+1, severity, finding.Location(), Preview(finding.Problem, 200))
	}
	return b.String()
}

// VerdictProgress shows the judge's conclusion with its decision on each
// review finding and any further gaps.
func VerdictProgress(summary string, review Review, verdict Verdict) string {
	var b strings.Builder
	b.WriteString("goal judge: " + Preview(summary, 180))
	for _, decision := range verdict.Decisions {
		if decision.Index < 1 || decision.Index > len(review.Findings) {
			continue
		}
		finding := review.Findings[decision.Index-1]
		if decision.Decision == "accept" {
			mark := "•"
			if finding.Blocking() {
				mark = "✗"
			}
			fmt.Fprintf(&b, "\n  %s F%d accepted: %s", mark, decision.Index, Preview(finding.Problem, 160))
			continue
		}
		fmt.Fprintf(&b, "\n  ✓ F%d dismissed: %s", decision.Index, Preview(decision.Reason, 160))
	}
	if !verdict.Done {
		for _, gap := range verdict.Gaps {
			fmt.Fprintf(&b, "\n  ✗ gap: %s", Preview(gap, 200))
		}
	}
	return b.String()
}

// BudgetLine shows what the goal spent of its budget.
func BudgetLine(state State, limits Limits, now time.Time) string {
	limits = state.BudgetLimits(limits)
	tokens := fmt.Sprintf("%s tokens", humanCount(state.TokensUsed))
	if limits.MaxTokens > 0 {
		tokens = fmt.Sprintf("%s/%s tokens", humanCount(state.TokensUsed), humanCount(limits.MaxTokens))
	}
	minutes := fmt.Sprintf("%d min", int64(state.Active(now)/time.Minute))
	if limits.MaxActiveTime > 0 {
		minutes = fmt.Sprintf("%d/%d min", int64(state.Active(now)/time.Minute), int64(limits.MaxActiveTime/time.Minute))
	}
	return tokens + ", " + minutes
}

func humanCount(value int64) string {
	switch {
	case value >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(value)/1_000_000)
	case value >= 1_000:
		return fmt.Sprintf("%.1fk", float64(value)/1_000)
	}
	return fmt.Sprintf("%d", value)
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func shortHash(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}
	return hash
}

// FailureReport shows every failing check the goal knows of with its full
// stored output: checks the sandbox blocked, the latest verification
// failures, and tasks whose own check failed. It backs /goal:why and the
// GoalStatus tool.
func FailureReport(state State) string {
	var b strings.Builder
	section := func(title string) { fmt.Fprintf(&b, "\n### %s\n", title) }
	writeFailures := func(failures []Failure) {
		for _, group := range groupSameScript(failures) {
			first := group[0]
			fmt.Fprintf(&b, "\n**%s** %s", shortSource(state, first.Source), first.Status)
			if first.Check != "" {
				fmt.Fprintf(&b, " — `%s`", first.Check)
			}
			b.WriteString("\n")
			for _, same := range group[1:] {
				fmt.Fprintf(&b, "Same check: %s `%s`\n", shortSource(state, same.Source), same.Check)
			}
			fmt.Fprintf(&b, "Reason: %s\n", Compact(first.Reason, 240))
			writeOutput(&b, first.Reason, first.Tail)
		}
	}
	if state.Stage == AwaitingInput && len(state.Blocked) > 0 {
		section("Blocked by the sandbox")
		writeFailures(state.Blocked)
	}
	if len(state.Failures) > 0 {
		title := "Failing checks from the last verification"
		if state.FailuresPass > 0 {
			title += fmt.Sprintf(" (pass %d)", state.FailuresPass)
		}
		section(title)
		writeFailures(state.Failures)
		if since := tasksDoneSince(state, state.FailuresPass); len(since) > 0 {
			fmt.Fprintf(&b, "\nDone since pass %d: %s. The next verification reruns these checks; until then they may already be fixed.\n", state.FailuresPass, strings.Join(since, ", "))
		}
	}
	if fromReview(state.Failures) && state.Review != nil {
		section("Where the review failures come from")
		writeLastReview(&b, state)
	}
	wroteTasks := false
	for _, task := range state.Tasks {
		if task.Status.Closed() || task.LastCheck == "" || task.Attempts == 0 || task.Status == TaskRunning {
			continue
		}
		if len(task.CheckHistory) > 0 && task.CheckHistory[len(task.CheckHistory)-1].Passed {
			continue
		}
		if !wroteTasks {
			section("Tasks whose check did not pass")
			wroteTasks = true
		}
		fmt.Fprintf(&b, "\n**%s** %s, %d attempts — `%s`\n", state.ShortTaskID(task.ID), task.Status, task.Attempts, task.Check.Label())
		fmt.Fprintf(&b, "Task: %s\nReason: %s\n", task.Title, Compact(task.LastCheck, 240))
		writeOutput(&b, task.LastCheck, task.LastCheckOutput)
	}
	if b.Len() == 0 {
		return "No failing checks recorded."
	}
	return strings.TrimSpace(b.String())
}

// PlanPosition places a task in the current plan: it is task n of total.
// Tasks the plan already closed count as before it. ok is false for a task
// outside the plan, such as one from a goal recorded before PlanTasks.
func (s State) PlanPosition(id string) (n, total int, ok bool) {
	closed := 0
	for _, planned := range s.PlanTasks {
		if planned == id {
			ok = true
			continue
		}
		if index := s.TaskIndex(planned); index >= 0 && s.Tasks[index].Status.Closed() {
			closed++
		}
	}
	return closed + 1, len(s.PlanTasks), ok
}

// PlanProgress says what the current plan will run: how many tasks, which
// are already closed, and each open task with its kind.
func PlanProgress(s State) string {
	if len(s.PlanTasks) == 0 {
		return ""
	}
	var open []string
	for _, id := range s.PlanTasks {
		index := s.TaskIndex(id)
		if index < 0 || s.Tasks[index].Status.Closed() {
			continue
		}
		task := s.Tasks[index]
		kind := "work"
		if task.Kind == KindCheck {
			kind = "check"
		}
		open = append(open, fmt.Sprintf("  • %s [%s] %s", s.ShortTaskID(id), kind, Preview(task.Title, 100)))
	}
	line := fmt.Sprintf("goal plan v%d: %d %s to run", s.PlanVersion, len(open), plural(len(open), "task", "tasks"))
	if done := len(s.PlanTasks) - len(open); done > 0 {
		line += fmt.Sprintf(" (%d of %d already closed)", done, len(s.PlanTasks))
	}
	if len(open) == 0 {
		return line
	}
	return line + "\n" + strings.Join(open, "\n")
}

// tasksDoneSince lists the tasks done in a pass after pass, by short ID.
func tasksDoneSince(state State, pass int) []string {
	if pass <= 0 {
		return nil
	}
	var done []string
	for _, task := range state.Tasks {
		if task.Status == TaskDone && task.LastPass > pass {
			done = append(done, state.ShortTaskID(task.ID))
		}
	}
	return done
}

func fromReview(failures []Failure) bool {
	for _, failure := range failures {
		if failure.Source == "review" || failure.Source == "judge" {
			return true
		}
	}
	return false
}

// writeLastReview says when the reviewer ran, what it found, what the prover
// showed and what the judge decided, so a review failure is traceable.
func writeLastReview(b *strings.Builder, state State) {
	line := func(format string, args ...any) { b.WriteString(cutLine(fmt.Sprintf(format, args...)) + "\n") }
	review := *state.Review
	when := fmt.Sprintf("pass %d", state.ReviewPass)
	if state.ReviewedAt != nil {
		when += ", " + state.ReviewedAt.Local().Format("Jan 2 15:04")
	}
	b.WriteString("\n")
	line("The reviewer ran after the checks passed (%s): %d findings, %d blocking.", when, len(review.Findings), review.BlockingFindings())
	if review.Summary != "" {
		line("Summary: %s", Preview(review.Summary, 240))
	}
	for i, finding := range review.Findings {
		what := finding.Severity
		if status := finding.ProofStatus(); status != "" {
			what += ", proof " + status
		}
		line("- F%d [%s] %s: %s", i+1, what, finding.Location(), Preview(finding.Problem, 160))
		if state.Verdict == nil {
			continue
		}
		if decision, ok := state.Verdict.Decision(i + 1); ok {
			line("  judge: %s — %s", decision.Decision, Preview(decision.Reason, 200))
		}
	}
	if state.Verdict != nil {
		outcome := "not done"
		if state.Verdict.Done {
			outcome = "done"
		}
		line("Judge: %s — %s", outcome, Preview(state.Verdict.Reason, 240))
	}
	line("Full review: the Review section of state.md (/goal:status names the file).")
}

const (
	reportExcerptLines = 20
	reportLastLines    = 10
	reportLineWidth    = 180
)

// writeOutput shows a check's output in two short blocks: the lines that
// report a failure, such as a test's "--- FAIL" and its messages, then the
// last lines. Long lines, such as JSON bodies, are cut.
func writeOutput(b *strings.Builder, reason, output string) {
	output = strings.TrimSpace(output)
	if output == "" {
		return
	}
	if excerpt := failureExcerpt(output, reason); len(excerpt) > 0 {
		fmt.Fprintf(b, "\nFailing lines:\n```text\n%s\n```\n", strings.Join(excerpt, "\n"))
	}
	last := strings.Split(LastLines(output, reportLastLines), "\n")
	for i := range last {
		last[i] = cutLine(last[i])
	}
	fmt.Fprintf(b, "\nLast lines:\n```text\n%s\n```\n", strings.Join(last, "\n"))
}

// failureSummaryLine matches lines that only repeat that something failed,
// such as Go's package "FAIL" lines and make's error line.
var failureSummaryLine = regexp.MustCompile(`^\s*(FAIL\s*$|FAIL\t|ok\s|make(\[\d+\])?: \*\*\*)`)

// testBoundary starts the output of another test; failure context stops there.
var testBoundary = regexp.MustCompile(`^\s*(=== (RUN|CONT|PAUSE)|--- (PASS|FAIL|SKIP)|PASS\s*$)`)

// failureExcerpt picks the lines that say what failed, with the messages
// around them, leaving out summary lines and the line the reason already
// shows.
func failureExcerpt(output, reason string) []string {
	lines := strings.Split(output, "\n")
	keep := make([]bool, len(lines))
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !failureLine.MatchString(line) || failureSummaryLine.MatchString(line) || (trimmed != "" && strings.Contains(reason, trimmed)) {
			continue
		}
		keep[i] = true
		// Go prints a test's messages before its "--- FAIL" line, most
		// other runners after it.
		for j := i - 1; j >= 0 && j >= i-failureContextBefore && !testBoundary.MatchString(lines[j]); j-- {
			keep[j] = true
		}
		for j := i + 1; j < len(lines) && j <= i+failureContextBefore && !testBoundary.MatchString(lines[j]) && strings.HasPrefix(lines[j], " "); j++ {
			keep[j] = true
		}
	}
	var excerpt []string
	for i, line := range lines {
		if !keep[i] || strings.TrimSpace(line) == "" {
			continue
		}
		if len(excerpt) == reportExcerptLines {
			excerpt = append(excerpt, "...")
			break
		}
		excerpt = append(excerpt, cutLine(line))
	}
	return excerpt
}

func cutLine(line string) string {
	if runes := []rune(line); len(runes) > reportLineWidth {
		return string(runes[:reportLineWidth]) + "…"
	}
	return line
}

// groupSameScript groups failures of one script run two ways, such as
// `bash x.sh` as evidence and `./x.sh` as a task's regression check.
func groupSameScript(failures []Failure) [][]Failure {
	var groups [][]Failure
	index := map[string]int{}
	for n, failure := range failures {
		key := failure.Status + "|" + scriptLabel(failure.Check)
		if failure.Check == "" {
			key = fmt.Sprintf("#%d", n)
		}
		if i, ok := index[key]; ok {
			groups[i] = append(groups[i], failure)
			continue
		}
		index[key] = len(groups)
		groups = append(groups, []Failure{failure})
	}
	return groups
}

func scriptLabel(label string) string {
	fields := strings.Fields(label)
	if len(fields) > 1 && (fields[0] == "bash" || fields[0] == "sh") {
		fields = fields[1:]
	}
	if len(fields) > 0 {
		fields[0] = strings.TrimPrefix(fields[0], "./")
	}
	return strings.Join(fields, " ")
}

// shortSource drops the goal prefix from task IDs in a failure source.
func shortSource(state State, source string) string {
	if state.ID == "" {
		return source
	}
	return strings.ReplaceAll(source, state.ID+"-", "")
}
