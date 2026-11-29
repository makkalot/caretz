---
name: verify
description: Verify a caretz change before calling it done or committing. Runs the checks that match the files changed (build, lint, unit, fake-LLM e2e, sandbox, doccheck). Use before every commit and whenever asked to verify or test a change.
---

# Verify a caretz change

## 1. Run the checks for this diff

```sh
bash .claude/skills/verify/verify.sh
```

It finds the changed files (committed on this branch, staged, unstaged, and
untracked) and runs only the checks they trigger:

| Changed | Checks |
|---|---|
| any Go file, `go.mod`, `go.sum` | gofmt, go vet, golangci-lint, build, `go test ./...`, fake-LLM e2e |
| `bench/**` | `make test-bench` |
| `internal/sandbox/**` | sandbox integration tests on this OS |
| `*.md`, `docs/**`, `site/**` | `make doccheck` |
| compaction / context code | `make test-compaction-e2e` (real model, skipped if none configured) |
| `internal/skills/**` | `make test-skills-e2e` (real model, skipped if none configured) |

Pass `--all` to run everything regardless of the diff.

## 2. If something fails

- Read the failure, fix the code, run the script again.
- At most 3 rounds. If it still fails, stop and report the failing command,
  the last error, and what you tried.
- Never make a check pass by editing the check, skipping a test, adding
  sleeps, or rerunning until it passes.

## 3. Report

End with the script's `Verified:` line, e.g.

```text
Verified: lint,build,unit,e2e,sandbox-darwin
```

The sandbox tests for the other OS run in CI; say that they're still pending.
