#!/usr/bin/env bash
# PreToolUse hook for Edit/Write/MultiEdit/NotebookEdit.
# A change shouldn't quietly modify the checks that judge it, so edits to
# check and CI files ask you first instead of going through silently.
set -uo pipefail

[ "${CARETZ_HEADLESS:-}" = 1 ] && exit 0

path=$(jq -r '.tool_input.file_path // .tool_input.notebook_path // ""')
root="${CLAUDE_PROJECT_DIR:-$(pwd)}"
rel="${path#"$root"/}"

case "$rel" in
  .agents/*|.claude/*|.codex/*|.github/*|.golangci.yml|.doccheck/*|Makefile|e2e/harness/*|e2e/story/*|bench/verifiers/*|REVIEW.md|scripts/dev-agent.sh)
    reason="$rel is part of the checks that judge changes. Approve only if this task is about the checks themselves."
    jq -n --arg r "$reason" '{
      hookSpecificOutput: {
        hookEventName: "PreToolUse",
        permissionDecision: "ask",
        permissionDecisionReason: $r
      }
    }'
    ;;
esac
exit 0
