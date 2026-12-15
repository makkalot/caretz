---
title: "Run unattended"
weight: 15
description: "Let a goal decide on its own, then review what it decided."
---

# Run a Goal Unattended

Start a goal with `--auto` when you don't want to approve each step, but still
want to know afterwards what happened. The goal approves its own plans,
accepts the planner's evidence changes, and replans instead of stopping to
ask. At the end you get a report of everything it decided without you.

```text
/goal --auto Add a CSV export for the filtered report
```

When the goal ends, its result includes the report:

```text
### Decided without you (--auto)

- pass 1 · plan: Approved plan v1: approved by --auto
- pass 2 · evidence: Accepted the planner's evidence change — WEAKER
  - why: E1 runs the legacy suite, which the issue retires
  - still proves: the new suite covers every criterion
  - no longer proves: the legacy importer
  - ~ changes E1: `go test ./...` → `go test -run TestExport ./...` — WEAKER: runs only part of the tests
- pass 2 · plan: Approved plan v3: revised around the evidence change --auto accepted
- pass 3 · judge: Judged the review: 1 accepted, 1 dismissed; goal not done
  - F1 [major, proof confirmed] export.go:42 accepted: totals row is dropped when a filter is set
  - F2 [minor] export.go:10 dismissed: stale comment — why: cleanup only, no criterion depends on it

**Evidence now vs. the first approved plan**

- ~ changes E1: `go test ./...` → `go test -run TestExport ./...` — WEAKER: runs only part of the tests
```

Look for `WEAKER` and "no longer proves": these are where the finish line
moved. `judge` lines are the review findings the judge turned into work or
dropped, with its reason for each dismissal. The last section compares the evidence the goal ended with to the
evidence you would have approved at the start, so several small changes show
up as one diff.

Read the report again with `/goal:report`, or in the goal's `state.md`.
`/goal:status` shows a one-line count while the goal runs. You can also ask in
chat, for example "what did the goal change without me?"; the model reads the
same report with the `GoalReport` tool.

## Switch a Running Goal to `--auto`

Forgot the flag? Switch when you approve or retry:

```text
/goal:approve --auto
/goal:retry --auto also export the totals row
```

`/goal:approve --auto` lets you review the first plan yourself and leave the
rest to the goal; the approval prompt offers it. The report marks where you
switched, so you can tell what you decided from what the goal decided:

```text
- pass 1 · switched: You approved plan v1 and switched the goal to --auto
```

## `--yes` or `--auto`

| | `--yes` | `--auto` |
|---|---|---|
| Plans | approves them | approves them |
| Planner questions with a default | takes the default | takes the default |
| Evidence changes the planner proposes | asks you | accepts up to 3 per goal |
| Checks that fail again after a replan | asks you | replans |
| `/goal:retry` | waits for `/goal:approve` | keeps running unattended |

Both record what they decided, so a `--yes` goal has a report too. Use
`/goal:retry --no-auto` to take over a goal you started with `--auto`: the
retried plan waits for your approval, and later steps ask you again.

## What Still Stops

An unattended goal still pauses for things only you can decide:

- Evidence files that changed after they were frozen. A worker edited the
  tests that judge its own work, so you review the diff.
- Checks the sandbox refused. Only you can grant access.
- A fourth evidence change. After three, the goal asks about the next one.
- A planner question with no default answer.

The [budget](models-and-budget.md) and the no-progress stop end a run that
goes in circles. An attended goal asks whether to continue when its budget
runs out; an unattended one ends as `over_budget`, and `/goal:resume`
continues it with another budget.
