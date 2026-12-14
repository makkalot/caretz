# /goal: prove review findings before they block

## Why

After every check passes, the reviewer reads the change and reports findings,
and the judge (no tools) accepts or dismisses each blocker or major one. In
practice a "major" is often an opinion: the reviewer can't run anything, the
judge can't check the claim, and accepting is the easy path. Each accepted
finding starts a replan, so goals loop on findings nobody proved.

## Flow

```text
checks pass
  → reviewer  (read-only)            findings on this goal's changes + how to prove each
  → prover    (sandboxed, worktree)  tries to prove each blocker/major; leaves a proof
  → harness   re-runs every proof itself; its result is the only one that counts
  → judge     (no tools)             decides from checks, findings and harness-run proofs
```

Only a finding the harness reproduced (**confirmed**) can block the goal.
Everything else reaches the judge as minor.

## Reviewer

- Reviews only this goal's changes: the change set `goalChangeSet` computes.
  Pre-existing problems are out of scope. A blocker/major outside the change
  set is demoted to minor in code, not just asked for in the prompt.
- Two questions: was the plan implemented (each task and criterion, with the
  changed code that implements it), and does the evidence test the right
  thing (would the check fail if the feature were broken?).
- Each blocker/major carries a `proof` hint: the test to write or the mutation
  to try, and the command that would show it.
- The goal role system prompt drops "strict".

## Prover

A new role, `prover`, on the verifier model (no new config key).

- Runs once per blocker/major finding, at most **5 per round**, in order of
  severity. Findings over the cap reach the judge unproven.
- Works in a throwaway **git worktree outside the workspace** (the session's
  temp dir). The harness creates it at the goal's base revision, copies in
  every file that differs in the workspace, and commits that snapshot inside
  the worktree, so the prover's own `git diff` shows only its proof.
- Its tools (Read, Grep, Find, Ls, Edit, Write, Bash) are rooted in the
  worktree. The sandbox makes a command's working directory writable, so the
  prover writes in the worktree and the real workspace stays read-only to it.
  Nothing in its prompt mentions sandbox access.
- Returns `{kind, command, explanation}` or "could not prove":
  - `test`: a new or changed test that fails because of the bug. Expect the
    command to fail.
  - `mutation`: a change to the implementation that breaks the feature while
    an evidence or task check still passes. Expect the command to pass.
- No git ignored dependencies are linked in (`node_modules`, caches). Setup
  failures come out as inconclusive, which tells us whether that's needed.

## Harness re-run

The harness captures the prover's change as a patch (`git diff` against the
snapshot commit, untracked files included), resets the worktree, and replays it:

| kind     | control run (snapshot, no patch) | proof run (snapshot + patch) | confirmed when            |
|----------|----------------------------------|------------------------------|---------------------------|
| test     | —                                | command                      | proof run fails (a real failure, not invalid or env-blocked) |
| mutation | command must pass                | command                      | control passes and proof run passes |

A control run that fails, or a proof run that is invalid or env-blocked, is
**inconclusive**. A proof run with the other result is **rejected**. Each run
uses the check timeout. Prover tokens are charged to the goal budget. The
worktree is removed when the round ends.

## Judge

Sees each finding with its proof status, command, patch and harness output.
Only confirmed findings are blocking, so only they must be accepted or
dismissed with a reason. The rule "done=true only with no accepted blocking
finding" stays.

## Replan

An accepted confirmed `test` finding reaches the planner with its proof patch
and command. The planner must adopt the proof test into the repository and
use the command as the fix task's check, so the fix is graded by the test
that showed the bug. Plan validation enforces that some task's check runs
the proof command.

An accepted `mutation` finding means an evidence check is too weak. It goes
through the existing evidence-change path (the user decides, or `--auto`
accepts it).

## Not git, no base revision

The prover is skipped. Every finding stays unproven and can't block. The
judge still sees all of them.

## Later

- When evidence is changed to answer a mutation finding, re-run the mutation
  and require the new check to fail on it.
- Link ignored dependency directories into the worktree if inconclusive
  results show it's needed.
