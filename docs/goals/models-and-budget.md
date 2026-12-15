---
title: "Models and budget"
weight: 20
description: "A different model per role, and token and time limits."
---

# Models and Budget

Plan and verify with a strong model while a cheaper or local model writes the
code:

```text
/goal --planner-model anthropic/claude-opus-5-5 --planner-reasoning high --worker-model local/qwen-code Add a CSV export for the filtered report
```

When a cheap worker keeps stalling, retry with a stronger one:

```text
/goal:retry --worker-model anthropic/claude-opus-5-5
```

`--model` sets all three roles, `--verifier-model` picks the model for the
reviewer, the prover and the judge, and a `--<role>-reasoning` value without a
model applies to the current model. To give one of those three its own model,
override the verifier for it:

```text
/goal --verifier-model anthropic/claude-opus-5-5 --prover-model local/qwen-code Add a CSV export for the filtered report
```

`--reviewer-model`, `--prover-model` and `--judge-model` (and their
`-reasoning` flags) take precedence over the verifier and `--model`; a
`--reviewer-reasoning`, `--prover-reasoning` or `--judge-reasoning` value
alone keeps the verifier's model. Every model is resolved before planning starts, so a typo
fails at once. The choice is saved with the goal, so answers, approval and
`/goal:resume` keep it after a restart. `/goal:approve` and `/goal:retry` take
the same flags.

## Give Long Goals a Bigger Budget

A goal's budget is 10 million tokens (completion plus uncached prompt tokens
across all roles) and 12 hours by default. When it runs out, the goal pauses
and asks whether to continue: `/goal:answer continue` grants another budget of
the same size and picks up where it paused, `/goal:answer <guidance>` does the
same and passes your note on, and `/goal:answer stop` ends it. An
[unattended](unattended.md) goal has nobody to ask, so it ends as
`over_budget`; `/goal:resume` continues it from there with another budget.
Raise the limits, or set role defaults, in a profile; `0`
disables the token limit:

```json
{
  "profiles": {
    "general": {
      "goal": {
        "maxTokens": 25000000,
        "maxDuration": "24h",
        "planner": {"model": "anthropic/claude-opus-5-5", "reasoning": "high"},
        "worker": {"model": "local/qwen-code"},
        "verifier": {"model": "anthropic/claude-opus-5-5", "reasoning": "high"},
        "prover": {"model": "local/qwen-code"}
      }
    }
  }
}
```

A role you leave out uses the session's current model; a reviewer, prover or
judge you leave out uses the verifier's. `/goal:status` and the
final message show what a goal spent, for example
`Spent: 1.2M/25.0M tokens, 38/1440 min`.
