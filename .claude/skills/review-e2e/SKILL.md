---
name: review-e2e
description: Check that every user-visible behavior change in the current caretz change has an e2e story scenario (e2e/*_test.go with the fake LLM), including negative scenarios for security and sandbox rules and regenerated .feature files. Use after changing flags, slash commands, tools, prompts, config loading, sessions, or sandbox behavior.
model: sonnet
---

# E2E scenario review

Follow `.claude/skills/review/SKILL.md` with categories: `e2e`, and the base
ref given as an argument, if any. It covers verifying the findings, writing
the round to the branch log, and the report.

After the report, offer to write each missing scenario in the feature the
report names, using the existing `e2e/story` helpers.
