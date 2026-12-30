---
name: review
description: Review the current caretz change against REVIEW.md with independent reviewers, deterministic verification, and a branch review log.
---

# Review a caretz change

On every invocation, including a resumed conversation, use the workspace
explicitly named in this prompt or the current Antigravity workspace.
Resolve its repository root and branch afresh. From that root, reread
`.claude/skills/review/SKILL.md` and follow all six steps using the tool
mappings below. Set that root explicitly for commands and subagent prompts,
and locate the branch log there. Discard paths and log details from earlier
turns. The Claude frontmatter is specific to Claude Code.

The prompt after `/review` can name any of `security`, `sandbox`, `e2e`,
and `design` and an optional base ref. For example, `/review sandbox
design against origin/main` runs those two categories against that base.
With no arguments, use the shared workflow's defaults. The review covers
the current checkout, including tracked and untracked working-tree changes.

- Start the reviewers together with the client's subagent tool
  (`invoke_subagent` in Antigravity, or Codex's subagent tools).
  Use the current working tree. Start a fresh read-only reviewer for
  each selected category. In Antigravity, use `define_subagent` with
  write tools disabled when available. In each prompt include the
  category and base ref and tell the reviewer to read and follow the body of
  `.claude/agents/caretz-reviewer.md`. Wait for all reports before verifying.
- When the shared workflow calls for a verifier, start one fresh verifier
  in the same workspace. Give it the round
  number, new findings and rechecks specified by the workflow, and tell it
  to read and follow the body of `.claude/agents/caretz-review-verifier.md`.
  The verifier uses the shared scratch script and confines check edits and
  execution to the scratch worktree.
- Use the client's default model selection for the session and its
  subagents. The Claude role files supply instructions only. Use
  the client's file editing tools for the review log and scratch tests.
- Tell reviewers and the verifier to use defensive security checks such
  as static analysis or tests of expected safeguards. Use `Check: none`
  when a finding would require developing or running an exploit to verify.
  Apply this rule to checks saved by earlier rounds as well.

Keep the shared log and report formats. For the closing triage referral,
point to `/review-triage` in Antigravity or `$review-triage` in Codex.
