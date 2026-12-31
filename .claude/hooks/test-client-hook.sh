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

for path in Makefile scripts/dev-agent.sh; do
  input=$(jq -n --arg cwd "$repo" --arg path "$path" '{cwd:$cwd,toolCall:{args:{Path:$path}}}')
  expect agy edit "$input" 0 '"decision": "force_ask"'
  CARETZ_HEADLESS=1 expect agy edit "$input" 0 '{}'
  CARETZ_MAINTENANCE=1 expect agy edit "$input" 0 '"decision": "force_ask"'

  patch=$(printf '*** Begin Patch\n*** Update File: %s\n*** End Patch\n' "$path")
  input=$(jq -n --arg cwd "$repo" --arg command "$patch" '{cwd:$cwd,tool_input:{command:$command}}')
  expect codex edit "$input" 2 'part of the checks'
  CARETZ_HEADLESS=1 expect codex edit "$input" 0 ''
  CARETZ_MAINTENANCE=1 expect codex edit "$input" 0 ''
  CARETZ_HEADLESS=true expect codex edit "$input" 2 'part of the checks'
done

for command in 'gh pr create -Ffixture.txt' 'gh pr create -dFfixture.txt' \
  'gh pr review 123 -aF fixture.txt' 'gh issue comment 123 "-Ffixture.txt"' \
  'gh pr create -l "--" -Fmissing.md' 'gh pr create -- --body-file=missing.md' \
  'gh pr create --bo "fixture"' 'gh pr create -t issue#123 -Ffixture.txt' \
  $'# \'\ngh pr create -Ffixture.txt\n# \'' \
  $'# \'\ngit commit -Ffixture.txt\n# \''; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_input:{command:$command}}')
  expect codex bash "$input" 2 'Use an inline commit message or GitHub body'
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,toolCall:{args:{CommandLine:$command}}}')
  expect agy bash "$input" 0 'Use an inline commit message or GitHub body'
done
input=$(jq -n --arg cwd "$repo" --arg command "gh pr create -l '--' -b 'Mention -Ffixture.txt'" \
  '{cwd:$cwd,tool_input:{command:$command}}')
expect codex bash "$input" 0 ''

for option in '-Ffixture.txt' '-aFfixture.txt' '-aF fixture.txt' '-tfixture.txt' \
  '-at fixture.txt' '--template=fixture.txt' '--pathspec-from-file fixture.txt' \
  '--paths=fixture.txt' '"-Ffixture.txt"'; do
  input=$(jq -n --arg cwd "$repo" --arg command "git commit $option" \
    '{cwd:$cwd,tool_name:"Bash",tool_input:{command:$command}}')
  expect codex bash "$input" 2 'Use an inline commit message'
done

for command in 'git -c commit.template=fixture.txt commit' \
  'git -C "some directory" -c commit.template=fixture.txt commit' \
  'git -C commit --no-pager commit -Ffixture.txt'; do
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,tool_input:{command:$command}}')
  expect codex bash "$input" 2 'Use an inline commit message'
  input=$(jq -n --arg cwd "$repo" --arg command "$command" \
    '{cwd:$cwd,toolCall:{args:{CommandLine:$command}}}')
  expect agy bash "$input" 0 'Use an inline commit message'
done
input=$(jq -n --arg cwd "$repo" --arg command 'git -C commit --no-pager commit -m "Fix"' \
  '{cwd:$cwd,tool_input:{command:$command}}')
expect codex bash "$input" 0 ''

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

# Capture launcher arguments without starting the clients.
(
  exec() {
    printf '%s\n' "$@"
    exit 0
  }
  export -f exec
  launcher="$hooks/../../scripts/dev-agent.sh"
  output=$(bash "$launcher" agy)
  settings=$(printf '%s\n' "$output" | tail -n 1)
  [[ "$output" == $'agy\n--sandbox\n--settings\n'* ]]
  jq -e '(.permissions | map_values(length)) == {allow: 65, ask: 3, deny: 2}' \
    <<<"$settings" >/dev/null
  output=$(CARETZ_HEADLESS=1 bash "$launcher" agy)
  [[ "$output" == $'agy\n--sandbox\n--dangerously-skip-permissions' ]]

  jq() { return 12; }
  export -f jq
  status=0
  output=$(bash "$launcher" agy) || status=$?
  [[ "$status" == 12 && -z "$output" ]]
  unset -f jq

  mkdir -p "$repo/scripts"
  cp "$launcher" "$repo/scripts/dev-agent.sh"
  launcher="$repo/scripts/dev-agent.sh"
  fixture=$(cd "$fixture" && pwd -P)

  exec() {
    printf '%s\n' "$TMPDIR" "${GOCACHE:-}" "$@"
    exit 0
  }
  export -f exec
  output=$(TMPDIR="$fixture" GOCACHE="$fixture/cache" CARETZ_HEADLESS=0 bash "$launcher" codex)
  [[ "$output" == "$fixture"$'\n'"$fixture/cache"$'\ncodex' ]]

  status=0
  output=$(CARETZ_CODEX_SCRATCH_DIR="$repo/scratch" CARETZ_HEADLESS=1 bash "$launcher" codex exec 2>&1) || status=$?
  [[ "$status" == 1 && "$output" == *'must be separate from the checkout'* ]]

  mkdir -p "$fixture/enclosing/.git"
  status=0
  output=$(CARETZ_CODEX_SCRATCH_DIR="$fixture/enclosing/scratch" CARETZ_HEADLESS=1 bash "$launcher" codex exec 2>&1) || status=$?
  [[ "$status" == 1 && "$output" == *"$fixture/enclosing/.git"* && ! -e "$fixture/enclosing/scratch" ]]

  # Inside a Codex sandbox the test fixture may already have a synthetic
  # .git ancestor. Run the rejection checks above even in that environment.
  parent=$(cd "$fixture" && pwd -P)
  while :; do
    if [[ -e "$parent/.git" || -L "$parent/.git" ]]; then
      printf 'Skipping successful headless launch checks under %s/.git\n' "${parent%/}"
      exit 0
    fi
    [[ "$parent" != / ]] || break
    parent=$(dirname "$parent")
  done

  scratch="$fixture/.repo-codex-$UID"
  for args in 'exec' 'exec resume'; do
    read -r -a subcommand <<<"$args"
    output=$(CARETZ_CODEX_SCRATCH_DIR= TMPDIR="$fixture" GOCACHE="$fixture/cache" CARETZ_HEADLESS=1 bash "$launcher" codex "${subcommand[@]}" "test prompt")
    expected=$(printf '%s\n' "$scratch/tmp" "$scratch/go-cache" codex --sandbox workspace-write \
      -c sandbox_workspace_write.network_access=true \
      -c "sandbox_workspace_write.writable_roots=[\"$scratch\"]" \
      -c sandbox_workspace_write.exclude_tmpdir_env_var=true "${subcommand[@]}" "test prompt")
    [[ "$output" == "$expected" && -w "$scratch/tmp" && -w "$scratch/go-cache" ]]
    [[ "$(find "$scratch" -type d -perm 0700 | wc -l)" -eq 3 ]]
  done

  scratch="$fixture/custom scratch"
  output=$(CARETZ_CODEX_SCRATCH_DIR="$scratch" CARETZ_HEADLESS=1 bash "$launcher" codex exec "test prompt")
  [[ "$output" == "$scratch/tmp"$'\n'"$scratch/go-cache"$'\n'codex$'\n'* ]]
)
printf 'Hook adapter checks passed.\n'
