#!/usr/bin/env bash
# The review log for the current branch: every round's findings and what was
# decided about them. It lives in .caretz/reviews/ (gitignored), one file per
# branch. Edit it with the Edit/Write tools; this script only locates and
# prints it.
#
# Usage: bash .claude/skills/review/review-log.sh <path|show|next-round>
#   path        print the log path, creating the file with a header if missing
#   show        print the log, or a note that this branch has no rounds yet
#   next-round  print the number the next round should use
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 1

branch=$(git rev-parse --abbrev-ref HEAD)
[ "$branch" = "HEAD" ] && branch="detached-$(git rev-parse --short HEAD)"
slug=$(tr '/ ' '__' <<<"$branch")
log=".caretz/reviews/$slug.md"

ensure() {
  [ -f "$log" ] && return
  mkdir -p "$(dirname "$log")"
  printf '# Review log: %s\n\nStatuses: open, fixed, rejected, dismissed (branch), accepted (REVIEW.md), issue suggested, issue #N\n' "$branch" >"$log"
}

case "${1:-}" in
  path)
    ensure
    echo "$log"
    ;;
  show)
    if [ -f "$log" ]; then
      cat "$log"
    else
      echo "No previous review rounds for branch $branch."
    fi
    ;;
  next-round)
    last=$(grep -Eo '^## Round [0-9]+' "$log" 2>/dev/null | grep -Eo '[0-9]+' | sort -n | tail -n 1)
    echo $(( ${last:-0} + 1 ))
    ;;
  *)
    echo "usage: $0 <path|show|next-round>" >&2
    exit 2
    ;;
esac
