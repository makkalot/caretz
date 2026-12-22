---
name: review
description: Review the current caretz change against REVIEW.md with independent read-only reviewers (security, sandbox, e2e scenarios, design), a verifier that runs a deterministic check for each finding, and a branch review log so later rounds don't raise settled findings again. Use before opening a PR, when asked to review a change, or to rerun a review after fixes. The review-security, review-sandbox, review-e2e, and review-design skills run this flow for one category.
model: sonnet
---

# Review a caretz change

Arguments (both optional): the categories to run (default: whatever the plan
says) and a base ref (default: merge-base with `origin/main`).

Don't fix anything during the review. Afterwards, offer to fix the
Confirmed Important findings together with the checks that prevent them, and point to `/review-triage` for decisions.

Keep your own part small: the subagents do the reading and checking. Don't
read the diff or the code yourself beyond what merging the reports needs.

## 1. Set up the round

```sh
bash .claude/skills/review/review-plan.sh [base-ref]
bash .claude/skills/review/review-log.sh path
bash .claude/skills/review/review-log.sh next-round
git rev-parse --short HEAD
```

Call the round number `N`.

- Run only the categories the plan marks `run`. If the user named
  categories, run those even if the plan says `skip`.
- If every category is skipped, report that and stop. Don't start any
  subagents.
- From the log, collect the earlier findings with `Status: open` that have
  a `Check:` block. These are the rechecks for step 3.

## 2. Run the reviewers in parallel

In one message, start one `caretz-reviewer` subagent per category, each with
only this prompt:

```text
Review category: <category>. Base ref: <ref or "default">.
Follow your instructions and return the report.
```

Don't pass on your own view of the change. Each reviewer should judge it
fresh, and it reads earlier rounds itself through the context script.

## 3. Verify

Give every Important and Pre-existing finding an id: `RN-SEC-1`,
`RN-SBX-1`, `RN-E2E-1`, `RN-DES-1`, numbered per category. Start one
`caretz-review-verifier` subagent with only:

- the round number `N`;
- **new**: each finding's id, severity, `file:line`, problem, scenario,
  and its full `Check:` block, copied exactly;
- **recheck**: each earlier open finding's id and its `Check:` block from
  the log.

Skip the verifier if both lists are empty.

Apply the verdicts:

- **Confirmed**: keep. Use the severity the verifier corrected, if it
  changed one.
- **Plausible**: move to "Needs a human look", marked **weak** with the
  reason (no check, or the check didn't run). Not blocking.
- **Rejected**: drop from the report, but log it as rejected with the
  verifier's reason.
- **Recheck**: `fixed` and `still open` come from the check, and they win
  over what a reviewer said. If the result is `check broken`, use the
  reviewer's view and note that the check needs updating.

Nits aren't verified. Keep at most 5 overall, best first.

## 4. Merge

- If two reviewers report the same problem at the same place, keep it once,
  under the higher-severity category (Security > Sandbox > E2E > Design).
- Keep `Root cause:` links, using the new ids.
- Keep each `Prevent:` line. If several findings share one, say so once and
  list their ids: one check that stops several bugs is worth doing first.
- Every Confirmed or Plausible Pre-existing finding becomes a suggested
  issue.
- Promote any "Outside this category" or "Noticed" line that nobody reported
  to "Needs a human look", marked `(unverified)`.

## 5. Write the round to the log

Edit the log file with the Edit tool. Don't rewrite it from memory, and
never use the shell to write it.

1. Update earlier findings: `fixed (RN)` from rechecks or reviewers;
   `open (reopened in RN: <what changed>)` for reopened ones. If the
   verifier returned a corrected test, replace that finding's `Check:` code.
2. Append the round. Keep each `Check:` block exactly as it ran, including
   the verifier's fixed test code, so the next round can rerun it:

```text
## Round N — <date> · head <sha> · base <sha> · <categories>

### RN-SEC-1 [Important · Confirmed] internal/tools/web.go:177
Problem: <one line>
Rule: Security 5
Scenario: <inputs> → <wrong result>
Fix: <smallest fix>
Prevent: <covered | ast | other check | none> — <one line>
Root cause: RN-SEC-2
Check: test
  File: internal/tools/zz_review_f1_test.go
  Run: go test ./internal/tools -run TestReview_F1_ -count=1
  Expect: FAIL, output contains "<text>"
  Code:
    <test file contents>
Status: open

### RN-SEC-2 [Pre-existing · Confirmed] internal/tools/web_http.go:88
Problem: <one line>
Suggested issue: <title> — <why it needs its own fix>
Prevent: <covered | ast | other check | none> — <one line>
Check: command
  Run: <command>
  Expect: <output>
Status: issue suggested

### RN-SBX-1 [Important · Plausible, weak] internal/sandbox/run_darwin.go:60
Problem: <one line>
Check: none — <why>
Status: open

### RN-DES-1 [Important · Rejected] internal/agent/loop.go:40
Problem: <one line>
Check: command — ran, didn't match
Status: rejected — <verifier's reason>
```

Log nits under one `### Nits` heading, one line each, ending with
`Status: open`.

## 6. Report

```text
# Review round N: <branch> vs <base>

Ran: <categories> · Skipped: <categories, with the plan's reason>
Blocking: <N> · Needs a human look: <N> (<N> weak) · Pre-existing: <N> · Nits: <N> · Rejected: <N>

## Blocking (Confirmed Important)
<id> <file>:<line> — <problem>
  Scenario / Check that showed it / Fix / Root cause

## Needs a human look (Plausible)
<id> <file>:<line> — <problem>
  Weak: <no check: reason | check didn't run: reason>

## Suggested issues
<id> <title> — <one line on why it needs its own fix>

## Prevention
<ids> <ast | other check> — <what it would flag, and where it goes>
<ids> none — <why no check can see it>

## Nits
...

Earlier rounds: <N> fixed, <N> still open, <N> reopened
Verdict: <ready to merge | fix the blocking findings first>
Reviewed: <categories>, round N
```

Put any warning about REVIEW.md not being on the base branch, or the change
editing REVIEW.md, at the top. End with one line: "To dismiss a finding, add
it to REVIEW.md, or file the suggested issues, run `/review-triage`."
