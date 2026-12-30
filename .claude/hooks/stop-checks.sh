#!/usr/bin/env bash
# Stop hook: when Go code changed, Claude can't finish while build, vet, or
# unit tests fail. Exit 2 sends the failure back so it keeps working.
# After 3 blocked stops in a row it lets Claude stop and tells you,
# so a stuck fix comes to a human instead of looping.
set -uo pipefail

input=$(cat)
session=$(jq -r '(.session_id // "unknown") | gsub("[^A-Za-z0-9_-]"; "_")' <<<"$input")
cd "${CLAUDE_PROJECT_DIR:-.}" || exit 0

changed=$(
  { git diff --name-only HEAD; git ls-files --others --exclude-standard; } 2>/dev/null |
    grep -E '\.go$|(^|/)go\.(mod|sum)$'
)
[ -z "$changed" ] && exit 0

counter="${TMPDIR:-/tmp}/caretz-stop-checks-$session"
out=$(mktemp)
trap 'rm -f "$out"' EXIT

if go build ./... >"$out" 2>&1 &&
   go vet ./... >>"$out" 2>&1 &&
   go test ./... >>"$out" 2>&1; then
  rm -f "$counter"
  exit 0
fi

rounds=$(( $(cat "$counter" 2>/dev/null || echo 0) + 1 ))
echo "$rounds" >"$counter"

if [ "$rounds" -ge 3 ]; then
  rm -f "$counter"
  jq -n '{systemMessage: "caretz: build/vet/tests still failing after 3 rounds. The agent stopped so you can take a look."}'
  exit 0
fi

{
  echo "Build, vet, or unit tests are failing (round $rounds of 3). Fix the cause before finishing;"
  echo "don't skip tests or edit the checks. Last lines:"
  tail -n 60 "$out"
} >&2
exit 2
