#!/usr/bin/env bash
# A throwaway copy of the current change for running review checks, so a
# verifier can add a test file without touching your working tree.
# Includes uncommitted and untracked changes.
#
# Usage: bash .claude/skills/review/scratch.sh create <name>   # prints the path
#        bash .claude/skills/review/scratch.sh remove <name>
set -uo pipefail

repo=$(git rev-parse --show-toplevel) || exit 1
cd "$repo" || exit 1

action=${1:-}
name=${2:-}
[ -n "$name" ] || { echo "usage: $0 <create|remove> <name>" >&2; exit 2; }
case "$name" in *[!A-Za-z0-9_-]*) echo "name must be [A-Za-z0-9_-]" >&2; exit 2 ;; esac
dir="${TMPDIR:-/tmp}"
dir="${dir%/}/caretz-review-$name"

case "$action" in
  create)
    if [ -e "$dir" ]; then
      git worktree remove --force "$dir" 2>/dev/null || rm -rf "$dir"
    fi
    # Snapshot staged + unstaged changes as a commit without touching the index.
    snap=$(git stash create 2>/dev/null)
    [ -n "$snap" ] || snap=HEAD
    git worktree add --quiet --detach "$dir" "$snap" || exit 1
    git ls-files --others --exclude-standard -z | while IFS= read -r -d '' f; do
      mkdir -p "$dir/$(dirname "$f")"
      cp -p "$f" "$dir/$f"
    done
    echo "$dir"
    ;;
  remove)
    git worktree remove --force "$dir" 2>/dev/null || rm -rf "$dir"
    git worktree prune
    ;;
  *)
    echo "usage: $0 <create|remove> <name>" >&2
    exit 2
    ;;
esac
