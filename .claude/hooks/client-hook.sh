#!/usr/bin/env bash
# Translate native hook payloads to the repository's existing check scripts.
set -uo pipefail

client=$1
event=$2
hooks=$(cd "$(dirname "$0")" && pwd -P) || exit 1
root=$(cd "$hooks/../.." && pwd -P) || exit 1

reject() {
  if [ "$client" = agy ]; then
    jq -n --arg reason "$1" '{decision: "deny", reason: $reason}'
    exit
  else
    printf '%s\n' "$1" >&2
    exit 2
  fi
}

if ! command -v jq >/dev/null; then
  if [ "$client:$event" = agy:stop ]; then
    printf '%s\n' '{"decision":"stop","reason":"caretz hooks require jq"}'
  elif [ "$client:$event" = codex:stop ]; then
    printf '%s\n' '{"systemMessage":"caretz stop checks require jq"}'
  elif [ "$client" = agy ]; then
    printf '%s\n' '{"decision":"deny","reason":"caretz hooks require jq"}'
  else
    reject "caretz hooks require jq"
  fi
  exit
fi

input=$(cat)
if ! cwd=$(jq -er 'objects | .cwd | if . == null then "" else strings end' <<<"$input"); then
  if [ "$event" != stop ]; then
    reject "Cannot read the caretz hook working directory"
  elif [ "$client" = agy ]; then
    printf '%s\n' '{"decision":"stop","reason":"Cannot read the caretz hook working directory"}'
  else
    printf '%s\n' '{"systemMessage":"Cannot read the caretz hook working directory"}'
  fi
  exit
fi
if [ -z "$cwd" ] || ! CDPATH= cd -- "$cwd" 2>/dev/null; then
  # Never approve an escalation when its actual working directory is unknown.
  [ "$event" != permission ] || exit 0
  # Resumed conversations can retain a removed worktree in their payload.
  case "$(pwd -P 2>/dev/null)" in
    "$root"|"$root"/*) ;;
    *) cd -- "$root" || reject "Cannot enter the caretz repository root" ;;
  esac
fi
export CLAUDE_PROJECT_DIR="$root"

case "$event" in
  bash)
    if [ "$client" = agy ]; then
      input=$(jq -e '{tool_input: {command: (.toolCall.args.CommandLine | strings | select(length > 0))}}' <<<"$input") ||
        reject "Cannot read Antigravity command"
    else
      jq -e '.tool_input.command | strings | select(length > 0)' <<<"$input" >/dev/null ||
        reject "Cannot read Codex command"
    fi
    message=$(bash "$hooks/guard-bash.sh" --inline-attribution-only 2>&1 <<<"$input") ||
      reject "${message:-caretz command guard failed}"
    ;;
  edit)
    if [ "$client" = agy ]; then
      paths=$(jq -er '.toolCall.args.Path | strings | select(length > 0 and
        (explode | all(. != 0 and . != 10 and . != 13)))' <<<"$input") ||
        reject "Cannot read Antigravity edit path"
    else
      patch=$(jq -er '.tool_input.command | strings' <<<"$input") ||
        reject "Cannot read Codex patch"
      paths=$(awk '{
        sub(/^[[:space:]]+/, "")
        if (sub(/^\*\*\* ((Add|Delete|Update) File|Move to):[[:space:]]*/, "")) {
          sub(/[[:space:]]+$/, "")
          print
        }
      }' <<<"$patch") || reject "Cannot parse Codex patch targets"
      [ -n "$paths" ] || reject "Cannot determine Codex patch targets"
    fi
    if [ "$client" = codex ] && [ "${CARETZ_MAINTENANCE:-}" = 1 ]; then
      exit 0
    fi
    while IFS= read -r path; do
      [ -n "$path" ] || reject "Empty edit path"
      # Check both the named entry and the resolved target. New files can
      # still have symlinked parents. Isolated Python avoids workspace imports.
      targets=$(python3 -I -c '
import json
import os
import sys

def resolve(path):
    try:
        return os.path.realpath(path, strict=True)
    except FileNotFoundError:
        return os.path.realpath(path)

path = sys.argv[1]
parent, name = os.path.split(path)
entry = os.path.join(resolve(parent or "."), name)
for target in dict.fromkeys((os.path.abspath(path), entry, resolve(path))):
    print(json.dumps({"tool_input": {"file_path": target}}))
' "$path") || reject "Cannot resolve caretz edit path"
      reason=$(
        while IFS= read -r target; do
          bash "$hooks/guard-checks.sh" <<<"$target" || exit
        done <<<"$targets" | jq -r '.hookSpecificOutput.permissionDecisionReason // empty'
      ) || reject "caretz protected-edit guard failed"
      if [ -n "$reason" ]; then
        if [ "$client" = agy ]; then
          jq -n --arg reason "$reason" '{decision: "force_ask", reason: $reason}'
        else
          reject "$reason Start Codex with CARETZ_MAINTENANCE=1 for approved maintenance."
        fi
        exit
      fi
    done <<<"$paths"
    ;;
  permission)
    if [ "$client" != codex ] || [ "${CARETZ_HEADLESS:-}" != 1 ]; then
      exit 0
    fi
    workdir=$(pwd -P) || exit 0
    case "$workdir" in
      "$root"|"$root"/*) ;;
      *) exit 0 ;;
    esac
    command=$(jq -er 'select(.tool_name == "Bash") | .tool_input.command | strings' <<<"$input") || exit 0
    # Only auto-approve the three repository Git prompts. Leave compound
    # commands and other sandbox escalations to the normal approval flow.
    case "$command" in
      *[';&|<>`$(){}*?']*|*'['*|*']'*|*\\*|*$'\n'*|*$'\r'*) exit 0 ;;
      'git commit'|'git commit '*|'git push'|'git push '*|'git reset --hard'|'git reset --hard '*) ;;
      *) exit 0 ;;
    esac
    directory=$workdir
    while [ "$directory" != "$root" ]; do
      if [ -e "$directory/.git" ] || [ -L "$directory/.git" ]; then
        exit 0
      fi
      directory=${directory%/*}
    done
    toplevel=$(git rev-parse --show-toplevel 2>/dev/null) || exit 0
    [ "$toplevel" = "$root" ] || exit 0
    python3 -I "$hooks/git-command.py" approve "$root" <<<"$command" || exit 0
    if bash "$hooks/guard-bash.sh" --inline-attribution-only <<<"$input" >/dev/null 2>&1; then
      printf '%s\n' '{"hookSpecificOutput":{"hookEventName":"PermissionRequest","decision":{"behavior":"allow"}}}'
    fi
    ;;
  stop)
    if [ "$client" = agy ]; then
      # Leave canceled, errored, and still-active conversations alone.
      if ! jq -e '.fullyIdle and (.terminationReason == "NO_TOOL_CALL")' <<<"$input" >/dev/null; then
        printf '%s\n' '{"decision":"stop"}'
        exit
      fi
      input=$(jq '{session_id: .conversationId}' <<<"$input")
    fi
    if [ "$client" = codex ]; then
      exec bash "$hooks/stop-checks.sh" <<<"$input"
    fi
    if message=$(bash "$hooks/stop-checks.sh" 2>&1 <<<"$input"); then
      decision=stop
      reason=$(jq -Rrs 'fromjson? | .systemMessage // empty' <<<"$message")
    else
      decision=continue
      reason=$message
    fi
    jq -n --arg decision "$decision" --arg reason "$reason" \
      '{decision: $decision, reason: $reason}'
    ;;
  *) exit 1 ;;
esac

if [ "$client" = agy ] && [ "$event" != stop ]; then
  printf '%s\n' '{}'
fi
