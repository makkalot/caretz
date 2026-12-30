#!/usr/bin/env bash
# Start a contributor CLI with the repository's explicit permission mode.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$root"

client=${1:-}
if [ "$#" -gt 0 ]; then shift; fi

case "$client" in
  claude)
    if [ "${CARETZ_HEADLESS:-}" = 1 ]; then
      # Claude merges permission lists. Exclude project/local sources and
      # pass their repository hook settings back without the command rules.
      settings=$(jq -ce 'del(.permissions)' .claude/settings.json)
      exec claude --setting-sources user --settings "$settings" --permission-mode bypassPermissions "$@"
    fi
    exec claude "$@"
    ;;
  agy)
    if [ "${CARETZ_HEADLESS:-}" = 1 ]; then
      exec agy --sandbox --dangerously-skip-permissions "$@"
    fi
    settings=$(jq -cf .claude/hooks/agy-settings.jq .claude/settings.json)
    exec agy --sandbox --settings "$settings" "$@"
    ;;
  codex)
    printf '%s\n' 'Verify Codex trusts this checkout and its hooks are approved in /hooks. Untrusted project configuration disables the Caretz guards.' >&2
    if [ "${CARETZ_HEADLESS:-}" = 1 ]; then
      export TMPDIR="$root/.caretz/tmp"
      mkdir -p "$TMPDIR"
      if [ -e "$TMPDIR/.git" ] || [ -L "$TMPDIR/.git" ]; then
        printf 'Codex temporary directory must not contain a .git entry: %s\n' "$TMPDIR" >&2
        exit 1
      fi
      if [ -z "${GOCACHE:-}" ]; then
        export GOCACHE="$root/.caretz/go-cache"
        mkdir -p "$GOCACHE"
      fi
      # The workspace already grants write access. Adding TMPDIR as a
      # separate sandbox root can leave a synthetic .git entry in it.
      exec codex --sandbox workspace-write \
        -c sandbox_workspace_write.network_access=true \
        -c sandbox_workspace_write.exclude_tmpdir_env_var=true "$@"
    fi
    exec codex "$@"
    ;;
  *)
    printf 'Usage: %s <claude|agy|codex> [CLI arguments...]\n' "$0" >&2
    exit 2
    ;;
esac
