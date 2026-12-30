#!/usr/bin/env bash
set -euo pipefail
unset CARETZ_HEADLESS CARETZ_MAINTENANCE

hooks=$(cd "$(dirname "$0")" && pwd -P)
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
repo="$fixture/repo"
mkdir -p "$repo/.claude/hooks" "$repo/.github"
cp "$hooks"/{client-hook,guard-checks,guard-bash,stop-checks}.sh "$hooks/git-command.py" "$repo/.claude/hooks/"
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

for path in $'line\nbreak' $'trailing\n'; do
  ln -s Makefile "$repo/$path"
  input=$(jq -n --arg cwd "$repo" --arg path "$path" '{cwd:$cwd,toolCall:{args:{Path:$path}}}')
  expect agy edit "$input" 0 '"decision": "deny"'
done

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

input=$(jq -n --arg cwd "$repo" '{cwd:$cwd,toolCall:{args:{Path:"Makefile"}}}')
expect agy edit "$input" 0 '"decision": "force_ask"'
CARETZ_HEADLESS=1 expect agy edit "$input" 0 '{}'
CARETZ_MAINTENANCE=1 expect agy edit "$input" 0 '"decision": "force_ask"'

patch=$(printf '*** Begin Patch\n*** Update File: Makefile\n*** End Patch\n')
input=$(jq -n --arg cwd "$repo" --arg command "$patch" '{cwd:$cwd,tool_input:{command:$command}}')
expect codex edit "$input" 2 'part of the checks'
CARETZ_HEADLESS=1 expect codex edit "$input" 0 ''
CARETZ_MAINTENANCE=1 expect codex edit "$input" 0 ''
CARETZ_HEADLESS=true expect codex edit "$input" 2 'part of the checks'

input=$(jq -n --arg cwd "$repo" \
  '{cwd:$cwd,tool_name:"Bash",tool_input:{command:"git commit --dry-run"}}')
CARETZ_HEADLESS=1 expect codex permission "$input" 0 ''
git -C "$repo" init -q
git -C "$repo" remote add origin https://example.invalid/caretz.git
mkdir -p "$repo/ordinary" "$repo/nested/checkout" "$repo/unregistered"
git -C "$repo/nested" init -q
git -C "$repo/unregistered" init -q --bare

for directory in "$repo/ordinary" "$repo/nested/checkout"; do
  for command in "git commit -m 'fixture'" "git push --dry-run origin" "git reset --hard HEAD"; do
    input=$(jq -n --arg cwd "$directory" --arg command "$command" \
      '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
    expected=''
    if [ "$directory" = "$repo/ordinary" ]; then
      expected='"behavior":"allow"'
    fi
    CARETZ_HEADLESS=1 expect codex permission "$input" 0 "$expected"
  done
done

for command in "git commit -m 'fixture'" "git push --dry-run origin HEAD:refs/heads/probe" \
  "git push -u origin main" "git reset --hard HEAD"; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
  expect codex permission "$input" 0 ''
  CARETZ_MAINTENANCE=1 expect codex permission "$input" 0 ''
  CARETZ_HEADLESS=1 expect codex permission "$input" 0 '"behavior":"allow"'
done
for command in 'git push --receive-pack=probe origin' 'git push --exec=probe origin' \
  'git push --receiv=probe origin' 'git push --exe=probe origin' \
  'git push --repo=origin' 'git push "--receive-pack=probe" origin' \
  'git push --dry-run unregistered' 'git push --dry-run'; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
  CARETZ_HEADLESS=1 expect codex permission "$input" 0 ''
done

for command in 'gh pr create -Ffixture.txt' 'gh pr create -dFfixture.txt' \
  'gh pr review 123 -aF fixture.txt' 'gh issue comment 123 "-Ffixture.txt"'; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_input:{command:$command}}')
  expect codex bash "$input" 2 'Use an inline commit message or GitHub body'
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,toolCall:{args:{CommandLine:$command}}}')
  expect agy bash "$input" 0 'Use an inline commit message or GitHub body'
done
input=$(jq -n --arg cwd "$repo" --arg command "gh pr create -b 'Mention -Ffixture.txt'" \
  '{cwd:$cwd,tool_input:{command:$command}}')
expect codex bash "$input" 0 ''

for option in '-Ffixture.txt' '-aFfixture.txt' '-aF fixture.txt' '-tfixture.txt' \
  '-at fixture.txt' '--template=fixture.txt' '--pathspec-from-file fixture.txt' \
  '--paths=fixture.txt' '"-Ffixture.txt"'; do
  input=$(jq -n --arg cwd "$repo" --arg command "git commit $option" \
    '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
  expect codex bash "$input" 2 'Use an inline commit message'
  CARETZ_HEADLESS=1 expect codex permission "$input" 0 ''
done
for command in 'git commit --dry-run; git status' 'git commit -F missing.txt' 'git status'; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
  CARETZ_HEADLESS=1 expect codex permission "$input" 0 ''
done

input=$(jq -n --arg cwd "$repo" '{cwd:$cwd,toolCall:{args:{CommandLine:"sed -i s/a/b/ README.md"}}}')
CARETZ_HEADLESS=1 expect agy bash "$input" 0 '"decision": "deny"'
input=$(jq -n --arg cwd "$repo" '{cwd:$cwd,tool_input:{command:"sed -i s/a/b/ README.md"}}')
CARETZ_HEADLESS=1 expect codex bash "$input" 2 'in-place sed'

# The shared Stop script still attempts Go validation after a headless edit.
(
  export TMPDIR="$fixture"
  git() { [[ "$1" != diff ]] || printf 'fixture.go\n'; }
  go() { printf 'fixture build failure\n' >&2; return 1; }
  export -f git go
  input=$(jq -n --arg cwd "$repo" \
    '{cwd:$cwd,conversationId:"agy-headless",fullyIdle:true,terminationReason:"NO_TOOL_CALL"}')
  CARETZ_HEADLESS=1 expect agy stop "$input" 0 '"decision": "continue"'
  input=$(jq -n --arg cwd "$repo" '{cwd:$cwd,session_id:"codex-headless"}')
  CARETZ_HEADLESS=1 expect codex stop "$input" 2 'fixture build failure'
  if CARETZ_HEADLESS=1 CLAUDE_PROJECT_DIR="$repo" bash "$hooks/stop-checks.sh" \
    <<< '{"session_id":"claude-headless"}' >/dev/null 2>&1; then
    printf 'Claude Stop unexpectedly accepted a broken build\n' >&2
    exit 1
  else
    test "$?" -eq 2
  fi
)
printf 'Hook adapter checks passed.\n'
