#!/usr/bin/env bash
set -euo pipefail

hooks=$(cd "$(dirname "$0")" && pwd -P)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
repo="$fixture/repo"
mkdir -p "$repo/.claude/hooks" "$repo/.github"
cp "$hooks"/{client-hook,guard-checks,guard-bash}.sh "$repo/.claude/hooks/"
ln -s "$repo" "$fixture/checkout"
ln -s .github "$repo/checks"
ln -s Makefile "$repo/build-check"
ln -s README.md "$repo/.github/entry"

hook="$repo/.claude/hooks/client-hook.sh"

expect() {
  local client=$1 event=$2 input=$3 expected_status=$4 expected_output=$5
  local output status=0
  output=$(bash "$hook" "$client" "$event" 2>&1 <<<"$input") || status=$?
  if [ "$status" -ne "$expected_status" ] ||
    [[ "$output" != *"$expected_output"* ]] ||
    [[ -z "$expected_output" && -n "$output" ]]; then
    printf 'Expected status %s and %s; got status %s and %s\n' \
      "$expected_status" "$expected_output" "$status" "$output" >&2
    return 1
  fi
}

for header in \
  $'*** Update File: Makefile\r' \
  '   *** Update File:   Makefile   ' \
  '*** Add File: checks/new.yml' \
  '*** Update File: build-check' \
  '*** Delete File: .github/entry' \
  "*** Delete File: $fixture/checkout/.github/entry" \
  "*** Move to: $fixture/checkout/.github/new.yml"; do
  patch=$(printf '*** Begin Patch\n*** Update File: README.md\n%s\n*** End Patch\n' "$header")
  input=$(jq -n --arg cwd "$repo" --arg command "$patch" '{cwd:$cwd,tool_input:{command:$command}}')
  expect codex edit "$input" 2 'part of the checks'
done

input=$(jq -n --arg cwd "$repo" --arg path "$fixture/checkout/checks/new.yml" \
  '{cwd:$cwd,toolCall:{args:{Path:$path}}}')
expect agy edit "$input" 0 '"decision": "force_ask"'

input=$(jq -n --arg cwd "$repo" --arg command $'*** Begin Patch\r\n*** Add File: ordinary.txt\r\n*** End Patch\r\n' \
  '{cwd:$cwd,tool_input:{command:$command}}')
expect codex edit "$input" 0 ''

input=$(jq -n --arg cwd "$fixture/missing" '{cwd:$cwd,toolCall:{args:{CommandLine:"git status"}}}')
expect agy bash "$input" 0 '{}'
input=$(jq -n --arg cwd "$fixture/missing" '{cwd:$cwd,tool_input:{command:"git status"}}')
expect codex bash "$input" 0 ''
expect agy bash '{"toolCall":{"args":{"CommandLine":"git status"}}}' 0 '{}'
expect codex bash '{"tool_input":{"command":"git status"}}' 0 ''
expect codex bash '{"cwd":42,"tool_input":{"command":"git status"}}' 2 'Cannot read the caretz hook working directory'

# Outside the repo, relative edits fall back to the hook's repository root.
(
  cd "$fixture"
  expect agy edit '{"toolCall":{"args":{"Path":"Makefile"}}}' 0 '"decision": "force_ask"'
  input=$(jq -n --arg cwd "$fixture/missing" \
    '{cwd:$cwd,tool_input:{command:"*** Begin Patch\n*** Update File: Makefile\n*** End Patch"}}')
  expect codex edit "$input" 2 'part of the checks'
)

# Inside the repo, preserve the hook process's subdirectory for relative edits.
(
  cd "$repo/.github"
  expect agy edit '{"toolCall":{"args":{"Path":"workflow.yml"}}}' 0 '"decision": "force_ask"'
  input=$(jq -n '{tool_input:{command:"*** Begin Patch\n*** Add File: workflow.yml\n*** End Patch"}}')
  expect codex edit "$input" 2 'part of the checks'
)

input=$(jq -n --arg cwd "$repo" '{cwd:$cwd,tool_input:{command:0}}')
expect codex bash "$input" 2 'Cannot read Codex command'

input=$(jq -n --arg cwd "$repo" \
  '{cwd:$cwd,tool_input:{command:"git commit --dry-run -F missing.txt"}}')
expect codex bash "$input" 2 'Use an inline commit message'
input=$(jq -n --arg cwd "$repo" \
  '{cwd:$cwd,toolCall:{args:{CommandLine:"git commit --dry-run --file=missing.txt"}}}')
expect agy bash "$input" 0 'Use an inline commit message'
printf 'Hook adapter checks passed.\n'
