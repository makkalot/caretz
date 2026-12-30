#!/usr/bin/env bash
# Decide which review categories this change needs, from the changed paths,
# so /review doesn't start reviewers that have nothing to look at.
# Usage: bash .claude/skills/review/review-plan.sh [base-ref]
# Prints one line per category: "<category> run|skip (<reason>)".
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 1

ref=${1:-}
if [ -z "$ref" ]; then
  for r in origin/main main; do
    git rev-parse --verify -q "$r" >/dev/null && { ref=$r; break; }
  done
fi
base=$(git merge-base HEAD "$ref" 2>/dev/null || true)

changed=$(
  {
    if [ -n "$base" ]; then git diff --name-only "$base"; else git diff --name-only HEAD; fi
    git ls-files --others --exclude-standard
  } 2>/dev/null | sort -u
)

if [ -z "$changed" ]; then
  for c in security sandbox e2e design; do echo "$c skip (no changes)"; done
  exit 0
fi

decide() { # decide <category> <regex> <what it covers>
  local hits
  hits=$(grep -Ec "$2" <<<"$changed")
  if [ "$hits" -gt 0 ]; then
    echo "$1 run ($hits changed files: $3)"
  else
    echo "$1 skip (no changes to $3)"
  fi
}

decide security \
  '^(cmd|internal|lib|acp)/.*\.go$|^go\.mod$|^REVIEW\.md$|^\.claude/|^\.agents/|^\.codex/|^\.github/workflows/|^scripts/dev-agent\.sh$' \
  "Go code, go.mod, REVIEW.md, agent configuration, hooks, CI"

decide sandbox \
  '^internal/sandbox/|^docs/sandboxing/|^internal/(config|tools)/.*(sandbox|profile|permission|network|env)|^e2e/(working_safely|network_access|sandbox)' \
  "internal/sandbox, sandbox config/profiles/permissions, sandboxing docs"

# Behavior can only change through non-test Go code.
non_test=$(grep -E '^(cmd|internal|lib|acp)/.*\.go$' <<<"$changed" | grep -Evc '_test\.go$')
if [ "$non_test" -gt 0 ]; then
  echo "e2e run ($non_test changed non-test Go files may change behavior)"
else
  echo "e2e skip (no non-test Go code changed)"
fi

decide design '\.go$' "Go code"
