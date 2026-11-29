---
name: review-triage
description: Record a maintainer's decisions on caretz review findings from the branch review log — dismiss a finding for this branch only, accept a pattern permanently in REVIEW.md, or file suggested issues on GitHub — so later review rounds don't raise them again. Use when the user says a finding isn't real, wants to ignore it, accept it, or file issues, or names a finding id like R2-SEC-1.
model: sonnet
---

# Triage review findings

The user decides. Claude records the decision. Never dismiss, accept, or
file anything the user didn't ask for.

## 1. Show what's open

```sh
bash .claude/skills/review/review-log.sh show
```

If the user hasn't said what to do, list the findings whose status is
`open`, `issue suggested`, or Plausible, one line each with id, severity,
`file:line`, and problem. Then ask what to do with each one. Offer the
actions below, and accept short answers like "R2-SEC-1 dismiss: the path is
already resolved by the caller".

## 2. Apply each decision

Edit the log with the Edit tool, never the shell. Change only the
finding's `Status:` line, and keep the user's reason in their own words.

**Dismiss for this branch.** The finding is wrong or acceptable here, but
it's not a general rule.

```text
Status: dismissed (branch) — <reason> — <date>
```

**Accept permanently.** Any future change matching this pattern is fine.

1. Write the entry as a pattern, not as this one finding: what it looks
   like, where it applies, and why it's fine. Show it to the user and get a
   yes before editing.
2. Add it under `## Accepted` in `REVIEW.md` (replace `*(none yet)*` if it
   is still there):

   ```text
   - **<short pattern name>**: <what it looks like and where>. Not a
     problem because <reason>. (<user>, <date>, from <finding id>)
   ```

3. In the log: `Status: accepted (REVIEW.md: "<pattern name>")`.
4. Tell the user that reviews read REVIEW.md from `main`, so the entry
   applies to other branches only once it's merged. Suggest landing it in a
   small separate PR. Until then, the log status keeps it from being raised
   again on this branch.

**File an issue.** Use this for a Pre-existing finding with a suggested
issue, or anything the user wants tracked separately.

1. Look for an existing issue first:

   ```sh
   gh issue list --repo makkalot/caretz --state all --search "<2-4 key words>" --limit 10
   ```

   If one matches, show it and ask whether to link it instead.
2. Draft the issue in `.caretz/reviews/issues/<finding id>.md` with the
   Write tool:
   - **What's wrong**: the problem in one or two sentences, with `file:line`.
   - **Scenario**: inputs or state → wrong result, from the log.
   - **Why it's separate**: why it doesn't belong in the branch that found
     it, and which finding it caused, if any.
   - **Suggested fix**: a direction, not a full plan.
   - **Found by**: the review round and branch.
3. Show the title and body to the user. After they approve:

   ```sh
   gh issue create --repo makkalot/caretz --title "<title>" --body-file .caretz/reviews/issues/<finding id>.md
   ```

4. In the log: `Status: issue #<N>`, plus the URL.

**Fix.** Leave the status `open`. The next `/review` round marks it fixed
when the code shows it.

## 3. Confirm

Show the updated statuses in a short list. If a `REVIEW.md` entry was added,
remind the user that it's an uncommitted change to review and merge.
