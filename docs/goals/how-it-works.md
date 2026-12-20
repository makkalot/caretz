---
title: "How goals work"
weight: 30
description: "Checks, the reviewer, prover and judge, frozen evidence, and records."
---

# How Goals Work

A planner turns your goal into evidence and tasks, workers implement them one
at a time, and separate checks confirm the result. Neither the worker nor the
model grading it is trusted on its own.

## Tasks and Checks

Plans have two kinds of tasks. A *check* task only writes verification, such as
a test or script, and a *work* task changes the product. A work task is never
graded by a check it wrote itself: its check either exists already or is
written by an earlier check task. Every check is a command (an argv, or a
shell line when a pipeline is essential) that passes when it exits 0. When a
goal replans, the planner sends changes to the plan (add, revise or drop a
task) rather than a new plan, so finished tasks can never be redone or lost.

The planner plans and leaves debugging to others: it reads files, the web and
git history, but has no shell and cannot edit files. When it needs something
run or dug into, such as which Python the tests use or why a command fails
today, it asks an investigator one question:

```text
[goal-planner] ▶ Investigate: Which python do the tests run on, and is flask installed for it?
… goal-investigator ▶ Investigate: Which python do the tests run on, and is flask installed for it? · model qwen3-coder
[goal-investigator] ▶ Bash: python3 --version
```

An investigator runs on the worker's model with read-only file tools and a
shell, in the same sandbox as workers and grading, so it can run your test
suite and see what they would see. Frozen evidence stays read-only for it,
and its instructions forbid changing the project; only the files tests and
tools write as they run should change. It reports its answer with sources
and the commands it ran. The planner sees only that report, so its own context
stays on planning, and each question and answer is kept in the goal, so a
later replan doesn't ask again. Investigations count toward the goal's budget
and have no limit of their own.

Every role announces the model it runs on when it starts (`goal-planner ▶ Plan
remaining tasks · model …`), since one goal runs the planner, investigators,
workers, reviewer, prover and judge, often on different models.

After approval, Caretz runs one task at a time and immediately runs that task's
check:

- A failing check retries the task with the check output, as long as each
  attempt fails differently, for up to three attempts. The same failure twice,
  or a third failed attempt, sends the task back to the planner, which sees
  how many attempts it took.
- A worker whose model server becomes unreachable mid-task counts as a
  failed attempt, not a failed goal: Caretz keeps its work, waits a minute,
  runs the check, and retries the task if it fails. Any other worker error
  stops the goal; `/goal:retry` picks it up again.
- If a check fails again after the planner changed course, Caretz pauses and
  asks you what to do differently. This compares which check failed, not its
  output, so output that changes from run to run, such as temp file names,
  cannot hide the repeat.
- A broken check (missing or non-executable command, or a malformed
  invocation) goes back to the planner at once.
- A check slower than two minutes needs `timeout_seconds`; a timeout counts as
  a failure.

## Evidence Is Tried While Planning

A check with a typo fails before the work just like a good one, and would only
show up once the work is finished. So the plan you approve contains evidence
that already ran: before Caretz accepts a plan, it runs each new evidence
check and sends a broken one back to the planner with its output. These runs
use the same sandbox as investigators, workers and grading, so tests that
write fixtures, databases or caches behave as they will in the real run.
Frozen evidence stays read-only.

The planner gets three forms of each check, and ten minutes for all of them. A
check that needs more than five minutes is left to the run before the work,
and a check task's script is tried when that task finishes. Task checks are
only confirmed to parse and to name an existing executable.

## Evidence Runs Before the Work

The planner marks each evidence check as one that should fail before the work
(it tests new behavior) or pass (it guards what already works, like the build
or the existing tests). After approval and before the first task, Caretz runs
the evidence once and pauses if any check ends otherwise:

```text
Before any work, the evidence did not behave as the plan expects:
- E1 `go test ./report -run TestCSVExport`: already passes before any work, so it cannot show the goal was done (exit 0)
Answer to continue with this evidence anyway, or revise it with /goal:evidence --edit.
```

A check that passes too early can't show the goal was done. A guard that
already fails means the project was broken before the goal started, and the
workers would otherwise be blamed for it. A check that can't run at all, or
that the sandbox refuses, pauses here too, instead of partway through the run.

Evidence that a check task writes doesn't exist yet at the start. It runs as
soon as that check task's own check passes. If it doesn't end as expected, the
check task fails and retries with that reason, before any work task changes
the product. Once a worker has started on the product, evidence added later
gets no before-the-work run.

The reviewer and judge see each check's result before the work next to its
final result, so "failed before, passes now" counts as proof.

## Review, Proof and Judge

Once the tasks pass, Caretz reruns the approved goal evidence and each distinct
work task check to catch regressions. Check tasks' own checks aren't rerun:
they often pass only while the new tests still fail, which the work then
changes. Only when every check passes, an independent
reviewer reads the files the goal changed (with read-only tools) and answers
two questions: was the plan implemented, citing the code for each criterion,
and does the evidence test the right thing, so that a check would fail if its
feature broke. It rates findings blocker, major or minor. Only this goal's
changes are in scope; files that were already modified before the goal
started are kept out of the review's diff.

A finding blocks the goal only when it is proved. A prover takes each blocker
and major finding, at most five per pass, and tries to demonstrate it in a
throwaway git worktree outside your workspace, which holds the goal's changes:

- a **test** that fails because of the defect, or
- a **mutation** that breaks the feature while a goal check still passes.

Caretz then replays the proof on a clean copy and runs the command itself; the
prover's own runs don't count. A mutation also needs a control run that passes
on the unchanged copy. The proof is *confirmed* when the harness sees the
defect, and otherwise *rejected*, *inconclusive* or *unproven*. A blocker or
major finding in a file the goal didn't change is *out of scope* and isn't
tried. Outside a git repository nothing can be proved, so no finding blocks.

A judge then makes the final decision from the check results and the review
with its proofs. It must accept or dismiss, with a reason, every confirmed
finding, and cannot finish the goal while accepting one. Any gap or accepted
finding returns to the planner with a structured failure report. The fix of a
confirmed test proof must adopt that test and use its command as the task's
check, so the fix is graded by the test that showed the defect. If the same
failures repeat across two passes, the goal stops as stalled instead of
looping.

## Evidence the Worker Cannot Weaken

Evidence files, and the test files a test runner in the evidence runs (for
example every `*_test.go` and `testdata/` file for `go test`), are frozen when
the run starts or when the check task that writes them finishes. The sandbox
then makes them read-only for work tasks, so a worker cannot edit a test to
make it pass; changes to tests belong in check tasks. If a frozen file changes
anyway, Caretz pauses and asks you to review the change before verifying.

Replans cannot change the approved evidence either. When failing evidence is
itself wrong, the planner can only propose a change, and you decide on it; see
[When the planner wants different evidence](steering.md#when-the-planner-wants-different-evidence).
A goal started with `--auto` accepts the change itself and lists it in its
[report](unattended.md).

Some failures cannot be fixed by changing code, for example when the sandbox
denies a listening socket, network access, or a write outside the workspace.
The sandbox reports what it refused, so Caretz pauses with the blocked command
and the end of its output, and asks you to grant access or revise the evidence
instead of replanning around the restriction. After you answer, it reruns the
check. Refusals that tools recover from on their own, such as xcrun's cache in
the system temp directory on macOS, don't count: a check that fails next to
them is graded as an ordinary failure, so its real error reaches the worker. A
worker that needs a decision or a permission pauses the goal in the same way.

## Records

Every decision a goal makes, from the approved plan to each check result and
answer, is recorded as an event in the session's `events.jsonpl`. That log is
the goal's only record: `/goal:resume`, `/goal:status` and a reopened session
rebuild the goal from it, so an interrupted run continues exactly where it
stopped. Goals recorded by an older Caretz cannot be resumed or retried; start
a new goal instead.

`state.md` is a readable view of the same goal, regenerated after every step
with the plan, evidence, model assignment, short conclusions, failure reasons
and each failing check's output: its failure lines, such as `--- FAIL` with
the messages before it, and its end. Read it to follow a run; deleting
it loses nothing. Per-task attempt details live under `tasks/` in the session
directory.
