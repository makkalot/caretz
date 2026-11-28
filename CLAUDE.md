@AGENTS.md

## Claude Code workflow

- Before you say a change is done, or propose a commit, run the `verify` skill.
  Put its `Verified:` line in your summary and, once I approve the commit, as a
  trailer in the commit message.
- If a check still fails after 3 fix attempts, stop. Report the failing
  command, the last error, and what you tried. Don't keep looping.
- Flaky tests: never skip them, add sleeps, or rerun until they pass. Find the
  root cause. If you can't, say so and ask before deleting the test.
- Don't change the checks that judge your change (`.claude/`,
  `.github/workflows/`, `.golangci.yml`, `.doccheck/`, Makefile test targets)
  unless the task is about them. If you must, say so up front.
- When I correct you on the same thing twice, propose a hook, lint rule, or
  test that enforces it, instead of only remembering it.
