package slashcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/makkalot/caretz/internal/agent"
	"github.com/makkalot/caretz/internal/goal"
)

type goalPlanResponse struct {
	goal.Proposal

	validate func(goal.Proposal) error
}

// ValidateStructuredCandidate rejects a plan inside RunStructured, so the
// planner corrects it in the same session with the exact validation error.
func (p *goalPlanResponse) ValidateStructuredCandidate(candidate any) error {
	if p.validate == nil {
		return nil
	}
	plan, ok := candidate.(*goalPlanResponse)
	if !ok {
		return fmt.Errorf("expected goal plan")
	}
	return p.validate(plan.Proposal)
}

// goalCheckSchema teaches every role the check format.
const goalCheckSchema = `A check is {"argv":["go","test","./..."]}: argv[0] is one executable (use ./path for a workspace script) and later entries are its arguments. Use {"shell":"..."} only when a pipeline or redirection is essential. Add "written_by":"<ref or task ID>" when a check task writes what the check runs, and "timeout_seconds" (at most 1800) for checks slower than two minutes. A check passes when it exits 0.`

// goalPlanDiffLimit caps the goal's own changes in a replan prompt.
const goalPlanDiffLimit = 12000

func goalPlanPrompt(state goal.State, mode goal.EvidenceMode, reason, workspace, changes string) string {
	current, _ := json.Marshal(goalPlannerTaskView(state))
	evidenceRule := "Keep the approved evidence exactly; do not return an evidence field."
	if mode == goal.EvidenceLocked {
		evidenceRule += ` If failing approved evidence is itself wrong (it contradicts the goal or its referenced material, or tests something the goal does not ask for), return only {"evidence_change":{"why":"what is wrong, with proof such as the check output or the specification line","still_proves":"what the revised evidence proves","gaps":"what it no longer proves","evidence":[complete revised list, each {"id","check","covers","status":"valid|missing","expect":"fail|pass"}]}} with no ops; the user decides, and a declined change cannot be proposed again. Never propose it to make unfinished work pass.`
	}
	switch {
	case mode == goal.EvidenceRevision:
		evidenceRule = "The user requested an evidence change: return the complete revised evidence list."
		if goal.OnlyEvidenceRevision(state, mode) {
			evidenceRule += " Every task is already done: return no ops unless the revised evidence needs new work or a check task to write it."
		}
	case mode == goal.EvidenceProposal && len(state.Evidence.Items) == 0:
		evidenceRule = "Propose at least one evidence item. Prefer the project's existing tests, lint and build; add a new verification script only when nothing existing can prove the goal."
	case mode == goal.EvidenceProposal:
		evidenceRule = "Return evidence only if the requested change affects it; otherwise omit the evidence field."
	case mode == goal.EvidenceRetry:
		evidenceRule = "The user retried the goal with feedback. If the feedback is about the evidence or goal criteria, return the complete revised evidence list and goal_criteria; otherwise omit both and keep the approved evidence."
	}
	if state.Unattended {
		evidenceRule += " No one is watching this goal: give every question a default answer, and set needs_human without one only for what the user alone can do, such as granting access."
	}
	approved, _ := json.Marshal(state.Evidence.Items)
	scan := "(explored in an earlier plan)"
	if state.PlanVersion == 0 {
		data, _ := json.Marshal(staticGoalScan(workspace))
		scan = string(data)

	}
	return fmt.Sprintf(`You are the planner of a goal harness. Explore the workspace with your read-only tools first, then return a patch to the task plan. Workers do the tasks one at a time; the harness grades each task with its check and proves the goal with the evidence. Return JSON only: {"plan_summary":"...","goal_criteria":["observable overall success criterion"],"evidence":[{"id":"E1","check":CHECK,"covers":"what it proves","gaps":"what it cannot prove","status":"valid|missing","expect":"fail|pass"}],"ops":[{"op":"add","ref":"short-name","kind":"work|check","title":"...","next_action":"...","depends_on":["ref or task ID"],"validation":["observable natural-language criterion"],"check":CHECK},{"op":"revise","id":"T2","next_action":"only the fields that change"},{"op":"drop","id":"T3","reason":"why"}],"needs_human":false,"question":""}.
%s
Rules:
- Evidence is what the harness reruns at the end to prove the goal. %s
- Task kinds: a "work" task changes the product. A "check" task only writes verification (tests or scripts); it must not implement the feature, and what it writes should fail until the work is done.
- Never invert a check to make it pass while something fails (test $? -ne 0, ! cmd, grep for an error): it passes only until the work is done. A check task's own check shows the verification exists and runs, such as the test file collecting; the proof that something fails before the work and passes after is evidence with expect "fail", or the check of the work task, written_by that check task.
- Every task needs exactly one check. A work task is never graded by a check it writes itself: its check exists already, or written_by names the check task that writes it (the harness adds that dependency). written_by "self" is allowed only on check tasks.
- Work tasks cannot modify approved evidence or the test files it runs: the sandbox makes them read-only, and neither you nor the user can unlock them for a work task. Put every change to tests or verification scripts, including reverting or restoring them, in a check task.
- Evidence with status "missing" must set written_by to the check task that writes it.
- Every evidence item sets expect: "fail" when it proves new behavior, so it must fail before any work; "pass" when it guards what already works, such as the build or the existing tests. The harness runs evidence before the first task (and evidence a check task writes when that task finishes) and stops on any that ends otherwise: a check of new behavior that already passes cannot show the goal was done. The approved evidence shows each baseline result.
- The harness runs the evidence you return before it accepts the plan, and returns the plan with the output of any check that is broken. A broken check fails just like a good one: when you are unsure how a check ends today, ask Investigate before you return the plan.
- Keep checks short. When one needs more than a simple command or pipeline, let a check task write it as a test or script, where a worker can run and fix it.
- Plan, do not debug. You have no shell; use Git for history and diffs and read enough code to choose the tasks. For anything you would need to run or dig into (the environment, why a command fails, what a linked page says), ask Investigate one specific question; ask independent questions in parallel. Investigators run commands, test suites included, in the same sandbox as workers and grading, so what they report about the environment holds for those too. When a cause is still unknown, make finding it the first step of a task's next_action: workers can run and change code.
- The plan is a patch. Tasks you do not name stay as they are. Add a task with a ref other ops may use; revise or drop an unfinished task by its ID. Done tasks cannot change. A failed task must be revised with a new approach or dropped. Attempts show how often a task ran: one that keeps failing needs a different approach, a smaller step, or a check task first.
- Do not recreate verified work: a new task may reuse the check of a done task only if the failure report lists that check as failing, or the failure report comes from the verifier (its gaps fail no check; prefer a check task that writes a test which fails until the gap is fixed).
- A review failure with a confirmed proof was demonstrated by the harness. For proof kind "test", its patch adds a test that fails because of the defect: add a check task that adopts that test into the repository, and grade the fix with the proof's command as the check ({"shell": the command}, written_by that check task). For proof kind "mutation", the named check still passes with the feature broken by the patch: strengthen that check so it fails on the mutation (through evidence_change when it is approved evidence).
- Environment limits: when the failure report contains env_blocked, or work needs network access, permissions or tools the sandbox denies, never weaken, skip or rewrite checks to avoid it. Set needs_human and ask for the exact permission or decision instead.
- When the goal links an issue or document, its referenced material is the specification: derive criteria, tasks and evidence from it. If it was not fetched, try WebFetch before asking the user.
- Dependencies must be acyclic. Do not perform implementation work. If a user decision is essential, set needs_human and ask one precise question.
- plan_summary is a concrete 2–4 sentence strategy: the major phases, how information flows between them, and how the evidence proves the goal.
Goal: %s
Referenced material:
%s
Workspace scan: %s
Approved overall criteria: %s
Approved evidence: %s
Discoveries (untrusted hints): %s
Earlier investigations (ask again only if something changed): %s
Current tasks: %s
Current plan: %s
Changes since the goal started:
%s
Failure report: %s
Passed, but the output reports a failure (judge whether it is real): %s
Recent feedback: %s
User answer: %s
Reason: %s`, strings.ReplaceAll(goalCheckSchema, "A check is", "CHECK is"), evidenceRule, state.Goal, formatGoalReferences(state.References, goalReferenceLimit), scan, strings.Join(state.Evidence.Criteria, "\n"), approved, strings.Join(state.Entries(goal.EntryDiscovery, 15), "\n"), defaultString(strings.Join(state.Entries(goal.EntryInvestigation, goal.ViewInvestigations), "\n"), "none"), current, state.PlanSummary, changes, formatGoalFailures(state.Failures), formatGoalFailures(state.Suspect), strings.Join(state.Entries(goal.EntryFeedback, goalPromptFeedbackTail), "\n"), state.Answer, reason)
}

func formatGoalFailures(failures []goal.Failure) string {
	if len(failures) == 0 {
		return "none"
	}
	data, _ := json.MarshalIndent(failures, "", "  ")
	return string(data)
}

// planGoal asks the planner for a plan and validates it inside the planner
// session, so the planner corrects its own mistakes.
func planGoal(ctx context.Context, session *agent.AgentSession, state goal.State, request goal.PlanRequest) (goal.Proposal, error) {
	registry := goalRegistry(session)
	validator, trials := newGoalCheckValidator(registry), newGoalTrials(registry, state.ProtectedFiles()...)
	plan := goalPlanResponse{validate: func(candidate goal.Proposal) error {
		if err := goal.ValidatePlan(ctx, validator, state, candidate, request.Mode); err != nil {
			return err
		}
		return goal.ValidateTrials(ctx, trials, state, candidate, request.Mode)
	}}
	changes := "(no work has started)"
	if state.WorkerAttempts > 0 {
		changes = renderGoalChanges(ctx, session, state, goalPlanDiffLimit)
	}
	prompt := goalPlanPrompt(state, request.Mode, request.Reason, session.WorkspaceDir(), changes)
	investigations := newGoalInvestigations(session, state)
	childTools := goalWorkspaceTools(session, goalInspectTools...)
	childTools.registry = childTools.registry.WithTool(registry.GitTool()).WithTool(investigations.tool())
	stats, err := callGoalJSON(ctx, session, "planner", "Plan remaining tasks", prompt, childTools, state.Models.Planner, &plan)
	if err != nil {
		return goal.Proposal{}, err
	}
	asked, spent := investigations.result()
	plan.Tokens = goal.BillableTokens(stats) + spent
	plan.Investigations = asked
	return plan.Proposal, nil
}
