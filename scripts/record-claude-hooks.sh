#!/bin/sh
# Records the stdin JSON that real Claude Code sends to hooks, as golden
# files for caretz's compatibility tests (internal/hooks and internal/tools,
# TestClaudeGolden*). It needs `claude` installed and logged in, so it runs
# by hand, never in CI. Rerun it when Claude Code ships a new version: a diff
# in the recordings means Claude changed its hook format.
#
# Usage: scripts/record-claude-hooks.sh
#
# It runs `claude -p` once in a scratch git repo whose .claude/settings.json
# records every hook event caretz fires, then writes the payloads to
# internal/hooks/testdata/claude/<version>/. Your home directory and the
# scratch path are replaced with /home/user and /work, so review the files
# (git diff) before committing them anyway.
set -eu

repo_root=$(cd "$(dirname "$0")/.." && pwd)
version=$(claude --version | awk '{print $1}')
out="$repo_root/internal/hooks/testdata/claude/$version"

scratch=$(mktemp -d)
trap 'rm -rf "$scratch"' EXIT
raw="$scratch/raw"
work="$scratch/work"
mkdir -p "$raw" "$work/.claude"

cd "$work"
work_real=$(pwd -P)
git init -q
printf 'hello\nworld\n' > notes.txt
printf 'package main\n\nfunc main() {}\n' > main.go
git add . && git -c user.name=recorder -c user.email=recorder@example.invalid commit -qm init

# record.sh saves one payload per hook call. block.sh refuses any Bash
# command that mentions "forbidden" with exit 2, to record a blocked call.
cat > .claude/record.sh <<EOF
#!/bin/sh
cat > "\$(mktemp "$raw/payload.XXXXXX")"
EOF
cat > .claude/block.sh <<'EOF'
#!/bin/sh
if grep -q forbidden; then
  echo 'commands mentioning forbidden are blocked' >&2
  exit 2
fi
EOF
chmod +x .claude/record.sh .claude/block.sh

record='[{"hooks": [{"type": "command", "command": "\"$CLAUDE_PROJECT_DIR\"/.claude/record.sh"}]}]'
cat > .claude/settings.json <<EOF
{
  "hooks": {
    "PreToolUse": [
      {"matcher": "*", "hooks": [{"type": "command", "command": "\"\$CLAUDE_PROJECT_DIR\"/.claude/record.sh"}]},
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "\"\$CLAUDE_PROJECT_DIR\"/.claude/block.sh"}]}
    ],
    "PostToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "\"\$CLAUDE_PROJECT_DIR\"/.claude/record.sh"}]}],
    "PostToolUseFailure": [{"matcher": "*", "hooks": [{"type": "command", "command": "\"\$CLAUDE_PROJECT_DIR\"/.claude/record.sh"}]}],
    "UserPromptSubmit": $record,
    "Stop": $record,
    "SubagentStop": $record,
    "SessionStart": $record,
    "SessionEnd": $record
  }
}
EOF

prompt='This is a test of hook recording. Do these steps in order, one tool call each, and do not skip any:
1. Run the shell command `echo hello` with Bash.
2. Read notes.txt.
3. Read missing.txt. It does not exist; the error is expected.
4. Edit notes.txt: replace `hello` with `hi`.
5. In one MultiEdit call on main.go, replace `package main` with `package main // edited` and `func main() {}` with `func main() { println(1) }`. If you have no MultiEdit tool, use two Edit calls instead.
6. Write a new file new.txt containing `new`.
7. Find files matching `*.go` with Glob.
8. Search for `world` with Grep.
9. Fetch https://example.com with WebFetch and say what the page title is.
10. Run the shell command `echo forbidden` with Bash. A hook blocks it; that is expected, do not retry.
11. Use a subagent (the Agent or Task tool, general-purpose) to read notes.txt and report its first line.
Then reply with the single word: done.'

claude -p "$prompt" \
  --allowedTools "Bash Read Edit MultiEdit Write Glob Grep WebFetch Agent Task" \
  > "$scratch/answer.txt"

# Claude keeps transcripts under the project path with every character
# other than letters and digits turned into "-"; scrub that spelling too.
work_encoded=$(printf '%s' "$work_real" | sed 's/[^A-Za-z0-9]/-/g')

rm -rf "$out"
mkdir -p "$out"
n=0
# Oldest first, so the numbering follows the order Claude fired them.
for payload in $(ls -tr "$raw"); do
  n=$((n + 1))
  file="$raw/$payload"
  event=$(sed -n 's/.*"hook_event_name" *: *"\([A-Za-z]*\)".*/\1/p' "$file" | head -n 1)
  tool=$(sed -n 's/.*"tool_name" *: *"\([A-Za-z_]*\)".*/\1/p' "$file" | head -n 1)
  name=$(printf '%02d-%s' "$n" "${event:-unknown}")
  if [ -n "$tool" ]; then
    name="$name-$tool"
  fi
  sed -e "s|$work_real|/work|g" -e "s|$work|/work|g" -e "s|$work_encoded|-work|g" -e "s|$HOME|/home/user|g" \
    "$file" > "$out/$name.json"
done

echo "recorded $n payloads from Claude Code $version into ${out#"$repo_root"/}"
echo "Claude's answer: $(cat "$scratch/answer.txt")"
echo "review them with git diff before committing"
