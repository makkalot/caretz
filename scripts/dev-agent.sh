#!/usr/bin/env bash
# Start a contributor CLI with the repository's explicit permission mode.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$root"

client=${1:-}
if [ "$#" -gt 0 ]; then shift; fi

private_directory() {
  local dir=$1
  if [ ! -e "$dir" ] && [ ! -L "$dir" ]; then
    mkdir -m 700 -- "$dir" || return
  fi
  if [ -L "$dir" ] || [ ! -w "$dir" ] ||
    [ "$(find "$dir" -prune -type d -user "$UID" -perm 0700 -print)" != "$dir" ]; then
    printf 'Codex scratch directory must be writable, owned by you and mode 0700: %s\n' "$dir" >&2
    return 1
  fi
}

reject_git_ancestors() {
  local dir=$1
  while :; do
    if [ -e "$dir/.git" ] || [ -L "$dir/.git" ]; then
      printf 'Codex scratch directory must have no .git entry in it or its ancestors: %s\n' "$dir/.git" >&2
      return 1
    fi
    [ "$dir" != / ] || break
    dir=$(dirname -- "$dir")
  done
}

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
      scratch=${CARETZ_CODEX_SCRATCH_DIR:-"${root%/*}/.${root##*/}-codex-$UID"}
      parent=$(cd -- "$(dirname -- "$scratch")" && pwd -P)
      name=$(basename -- "$scratch")
      if [[ "$name" == . || "$name" == .. || "$name" == / ]]; then
        printf 'Codex scratch directory must name a dedicated directory: %s\n' "$scratch" >&2
        exit 1
      fi
      scratch="${parent%/}/$name"
      if [[ "$scratch/" == "$root/"* || "$root/" == "$scratch/"* ]]; then
        printf 'Codex scratch directory must be separate from the checkout: %s\n' "$scratch" >&2
        exit 1
      fi
      reject_git_ancestors "$scratch"
      private_directory "$scratch"
      export TMPDIR="$scratch/tmp" GOCACHE="$scratch/go-cache"
      private_directory "$TMPDIR"
      private_directory "$GOCACHE"
      reject_git_ancestors "$TMPDIR"
      reject_git_ancestors "$GOCACHE"
      writable_roots=$(jq -cn --arg scratch "$scratch" '[$scratch]')
      # Use a common writable parent so Codex does not mount protected
      # placeholders directly in either Go directory.
      exec codex --sandbox workspace-write \
        -c sandbox_workspace_write.network_access=true \
        -c "sandbox_workspace_write.writable_roots=$writable_roots" \
        -c sandbox_workspace_write.exclude_tmpdir_env_var=true "$@"
    fi
    exec codex "$@"
    ;;
  *)
    printf 'Usage: %s <claude|agy|codex> [CLI arguments...]\n' "$0" >&2
    exit 2
    ;;
esac
