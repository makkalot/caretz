---
name: review-design
description: Code quality review of the current caretz change against REVIEW.md, covering the Dependency Inversion Principle and caretz package layering, KISS, YAGNI, and Go error, goroutine, and context hygiene. Use for refactors, new packages or interfaces, or when asked about code quality.
model: sonnet
---

# Design review

Follow `.claude/skills/review/SKILL.md` with categories: `design`, and the
base ref given as an argument, if any. It covers verifying the findings,
writing the round to the branch log, and the report.

Design findings are mostly Nits. Don't treat them as blockers unless they are
Confirmed Important.
