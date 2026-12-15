---
title: "Answer, retry, stop"
weight: 10
description: "Respond to questions and change course mid-goal."
---

# Answer, Retry, and Stop

When a decision needs you, Caretz prints who asks, where your answer goes, the
question, and your options:

```text
Asked by: the worker of task T3 (Export the filtered rows)
Your answer goes to: the worker of task T3, which reruns the task with it

Which rows should the CSV contain?
Next:
- /goal:why — every failing check with its full output
- Ask in chat to investigate; the goal stays paused until you answer
- /goal:answer <your answer> — resume
```

A question comes from the planner, from a task's worker, or from the goal
harness itself (changed evidence, a check the sandbox refused, checks that keep
failing). An answer to a worker reruns its task without a new plan; an answer
to the planner makes a new plan. Answer with `/goal:answer Use the currently
filtered rows`. Plain messages go
to the model as usual and never resume the goal, so you can ask "why did T9
fail?" first. Other commands:

```text
/goal:why        every failing check with its full output, and the review behind a review failure
/goal:status     what it is doing and what it needs
/goal:report     what it decided without you (--yes, --auto)
/goal:resume     continue after an interruption, an answer from chat, or with another budget
/goal:stop       end a paused run
```

Pressing Esc while a goal runs interrupts it without losing anything:
`/goal:resume` continues the step it was in, with the same budget and approval.
A stopped goal continues only with `/goal:retry`.

## Ask the Model About a Paused Goal

In chat, the model can read the goal with `GoalStatus` and rerun a single check
with `GoalRunCheck` to test a theory; neither changes the goal. When it knows
the fix, it proposes it with `GoalAmend`: an answer to the question, or a
change to the evidence. You see the exact text and allow or deny it, each time;
there is no "allow for session". An approved answer waits for `/goal:resume`,
and an evidence change waits for `/goal:approve`.

These tools appear only once the session has a goal; the model learns about
them from a note on your next message, so the prompt cache is kept.

The model cannot resolve three kinds of pause: evidence files that changed
after they were frozen, checks the sandbox refused, and evidence changes the
planner proposed. For those it explains what happened and suggests the
command; you run it.

## When the Planner Wants Different Evidence

Evidence written at the start can turn out wrong. The planner cannot change it,
but when an evidence check fails it can propose a change: why the evidence is
wrong, what the new evidence proves and no longer proves, and each item it
adds, changes or removes. Changes that may prove less, such as a removed check
or a `-run` filter, are marked WEAKER:

```text
The planner proposes changing the approved evidence, which it may not do on its own.
Why the evidence is wrong: E5 runs the e2e suite twice in a row, but the backup test needs a quiet server
What the new evidence proves: every e2e scenario passes on a fresh server
Changes:
  ~ changes E5: `bash tests/scripts/verify_emctl_isolation.sh` → `bash tests/scripts/verify_emctl_isolation.sh --fresh-server`
```

In the terminal you pick Accept, Keep current evidence, or Stop in a question
picker, or type your own change. Elsewhere, answer with `/goal:answer accept`,
`/goal:answer keep`, or `/goal:answer <your own evidence change>`. Accept
revises the plan around the new evidence and continues, unless the revised
plan departs from what you accepted; then it waits for `/goal:approve`. Keep
makes the planner work within the current evidence and stops it from
proposing the same change again. `--yes` never accepts an evidence change;
`--auto` does and reports it (see [Run unattended](unattended.md)).

## Change Course

When the plan has gone wrong, tell the planner what to do differently:

```text
/goal:retry keep the old command as a deprecated alias instead of deleting it
/goal:retry drop the criterion about restoring other files; never revert my uncommitted changes
```

Retry works on a finished or stopped goal and on one paused for your answer or
approval. It revises the remaining work, keeps completed tasks as history, and
waits for `/goal:approve`, unless the goal runs with `--auto`.
`/goal:retry --auto` switches the goal to [run unattended](unattended.md) from
then on, and `/goal:retry --no-auto` switches it back. The planner sees your feedback on this retry and on
every later replan, and may revise the evidence when your feedback is about it.
Every replan opens with what changed:

```text
### Changes from plan v3 to v4 (evidence v1 to v2)

**Goal criteria**
- − Unrelated prior uncommitted edits are restored.

**Tasks**
- ~ T1 Remove the legacy /work slash-command implementation
  - next action: − Restore the unrelated paths, then remove the command
  - next action: + Remove the command; leave other uncommitted files alone
```

A bare `/goal:retry` keeps the approved evidence and just plans the remaining
work again. To change only what counts as done, use `/goal:evidence --edit
"describe the new evidence"`. Hand edits to `state.md` are not imported.
