---
title: "Goals"
description: "Describe an outcome; caretz plans, does, and proves it."
---

# Work Toward a Goal with Independent Checks

Describe the outcome you want, and Caretz plans the work, does it, and proves
it is done with real commands and an independent reviewer instead of just
claiming it.

```text
/goal Add a CSV export for the filtered report
```

`/goal` needs internal tasks, so it doesn't work with `--no-tasks`.

## Approve the Plan

Caretz first explores the project with read-only tools and shows the plan and
the exact commands it will use as evidence:

```text
### Evidence

- **E1** `go test ./report -run TestCSVExport` — export and filtering behave as specified _(fails before the work)_
- **E2** `go test ./...` — nothing else breaks _(passes before the work)_
```

Before any task runs, Caretz runs the evidence once to confirm it: E1 must fail
(otherwise it can't show the export was added) and E2 must pass (otherwise the
project was already broken). See
[Evidence runs before the work](how-it-works.md#evidence-runs-before-the-work).

Approve it, or ask for a change first:

```text
/goal:approve
/goal:approve --edit "Check the filtered-row case too"
```

Use `/goal --yes Add a CSV export for the filtered report` to start without
asking. Workers can't edit the evidence tests to make them pass. With
`--auto`, the goal also accepts the planner's evidence changes and reports
everything it decided without you when it ends; see
[Run unattended](unattended.md).

For a one-shot CLI run, the approval message includes the session ID. Reopen
that session with `-s` and run the printed `/goal:approve` command.
