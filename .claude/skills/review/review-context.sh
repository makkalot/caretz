#!/usr/bin/env bash
# Print what a reviewer needs for one REVIEW.md category: the rules (read from
# the base branch, so a change can't edit the rules that judge it), the
# changed files, and the diff.
# Usage: bash .claude/skills/review/review-context.sh <security|sandbox|e2e|design> [base-ref]
set -uo pipefail

cd "$(git rev-parse --show-toplevel)" || exit 1

category=${1:-}
case "$category" in
  security) heading="Security" ;;
  sandbox) heading="Sandbox" ;;
  e2e) heading="E2E scenarios" ;;
  design) heading="Design" ;;
  *) echo "usage: $0 <security|sandbox|e2e|design> [base-ref]" >&2; exit 2 ;;
esac

# --- Base: explicit ref, else merge-base with origin/main or main ------------
ref=${2:-}
if [ -z "$ref" ]; then
  for r in origin/main main; do
    git rev-parse --verify -q "$r" >/dev/null && { ref=$r; break; }
  done
fi
base=$(git merge-base HEAD "$ref" 2>/dev/null || true)

# --- Rules from the base branch ---------------------------------------------
rules=""
source="base branch ($ref)"
[ -n "$ref" ] && rules=$(git show "$ref:REVIEW.md" 2>/dev/null || true)
if [ -z "$rules" ]; then
  rules=$(cat REVIEW.md 2>/dev/null || true)
  source="working tree (WARNING: REVIEW.md isn't on $ref yet; this change may be editing its own rules)"
fi
if [ -z "$rules" ]; then
  echo "No REVIEW.md found." >&2
  exit 1
fi
if [ -n "$base" ] && ! git diff --quiet "$base" -- REVIEW.md 2>/dev/null; then
  source="$source. NOTE: this change edits REVIEW.md; review that edit as a Security item."
fi

section() { # print "## <name>" up to the next level-2 heading
  awk -v h="## $1" '
    $0 == h { on = 1; print; next }
    on && /^## [^#]/ { exit }
    on { print }
  ' <<<"$rules"
}

echo "# Review context: $category"
echo
echo "Rules from: $source"
echo
for s in Severity Checks "Root Causes" Prevention Evidence Skip Accepted "$heading"; do
  section "$s"
  echo
done

# --- Earlier rounds on this branch -------------------------------------------
echo "# Earlier review rounds on this branch"
echo
echo "Don't report again anything marked rejected, dismissed, accepted, or issue"
echo "(suggested or #N), unless the code it points at changed since that round"
echo "in a way that undoes the reason. Then report it as reopened and say what"
echo "changed. For each open finding in your category, say whether it's now"
echo "fixed or still open."
echo
bash "$(dirname "$0")/review-log.sh" show
echo

# --- Changes -----------------------------------------------------------------
echo "# Changed files (base: ${base:-none}, plus uncommitted and untracked)"
{
  [ -n "$base" ] && git diff --name-status "$base"...HEAD
  git diff --name-status HEAD
  git ls-files --others --exclude-standard | sed 's/^/A\t/'
} 2>/dev/null | sort -u -k2
echo

echo "# Diff"
max=4000
diff=$(
  {
    [ -n "$base" ] && git diff "$base" -- . ':(exclude)go.sum' ':(exclude)e2e/features/*.feature'
    [ -z "$base" ] && git diff HEAD -- . ':(exclude)go.sum'
  } 2>/dev/null
)
lines=$(wc -l <<<"$diff")
head -n "$max" <<<"$diff"
if [ "$lines" -gt "$max" ]; then
  echo
  echo "[diff truncated at $max of $lines lines; read the remaining files directly]"
fi
untracked=$(git ls-files --others --exclude-standard)
if [ -n "$untracked" ]; then
  echo
  echo "# Untracked files (read them directly)"
  echo "$untracked"
fi
