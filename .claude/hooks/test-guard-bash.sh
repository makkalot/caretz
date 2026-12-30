#!/usr/bin/env bash
# Tests for guard-bash.sh. Run: bash .claude/hooks/test-guard-bash.sh
set -uo pipefail

hook="$(dirname "$0")/guard-bash.sh"
fail=0

check() { # want (allow|deny), description, command
  local want=$1 name=$2 cmd=$3 got
  if jq -n --arg c "$cmd" '{tool_input: {command: $c}}' | bash "$hook" 2>/dev/null; then got=allow; else got=deny; fi
  if [ "$got" = "$want" ]; then echo "ok    $name"; else echo "FAIL  $name: got $got, want $want"; fail=1; fi
}

nl=$'\n'

# Heredocs that only feed a command are fine, whatever their text says.
check allow "commit message from a heredoc" "git commit -F - <<'EOF'${nl}Store reviews${nl}${nl}writes site/static/reviews/pr-<n>.html${nl}EOF"
check allow "heredoc body with > and tee in it" "cat <<EOF | grep x${nl}a > b, then tee c${nl}EOF"
check allow "indented <<- heredoc" "cat <<-EOF${nl}	x > y${nl}	EOF"
check allow "herestring" 'grep -c x <<<"$var"'
check allow "stderr to /dev/null" "cat <<EOF 2>/dev/null${nl}x${nl}EOF"

# Heredocs written to a file are not.
check deny "cat > file <<EOF" "cat > notes.txt <<EOF${nl}x${nl}EOF"
check deny "cat <<EOF > file" "cat <<'EOF' > notes.txt${nl}x${nl}EOF"
check deny "tee file <<EOF" "tee notes.txt <<EOF${nl}x${nl}EOF"
check deny "redirect after the heredoc block" "{ cat <<EOF${nl}x${nl}EOF${nl}} > notes.txt"

# Quoted text is data, not code.
check allow "commit message naming the sed flag" 'git commit -m "loosen the sed -i rule"'
check allow "commit message quoting a heredoc and a redirect" "git commit -m \"reads <<'EOF' and a > b\""
check allow "ANSI-C string with an escaped quote" "printf \$'it\\'s perl -pi\\n'"
check deny "quoted redirect target still counts" "cat > \"notes.txt\" <<EOF${nl}x${nl}EOF"
check deny "sed -i with a quoted script" 'sed -i "s/a/b/" f'
check deny "apostrophe in a heredoc body opens no string" "{ cat <<EOF${nl}don't${nl}EOF${nl}} > notes.txt"
check allow "<< inside quotes is no heredoc" "echo \"a <<EOF b\"${nl}grep x f > /dev/null"

# Quoted text that a shell runs is code again.
check deny "bash -c with sed -i" 'bash -c "sed -i s/a/b/ f"'
check deny "sh -c with a heredoc to a file" "sh -c 'cat > f <<EOF${nl}x${nl}EOF'"
check deny "eval with perl -pi" "eval \"perl -pi -e 's/a/b/' f\""
check deny "heredoc fed to bash" "bash <<'EOF'${nl}sed -i s/a/b/ f${nl}EOF"
check deny "string piped into zsh" "echo 'sed -i s/a/b/ f' | zsh"
check deny "nested bash -c" "bash -c \"sh -c 'sed -i s/a/b/ f'\""
check allow "bash -c with harmless code" 'bash -c "go test ./... > /dev/null"'
check allow "running a script with bash" "bash .claude/hooks/test-guard-bash.sh"
check allow "heredoc to a non-shell command" "cat <<'EOF' | grep x${nl}sed -i s/a/b/ f${nl}EOF"

# The other rules.
check deny "sed -i" "sed -i 's/a/b/' f"
check deny "perl -pi" "perl -pi -e 's/a/b/' f"
check deny "agent trailer on a commit" 'git commit -m "x" -m "Co-Authored-By: Claude <noreply@anthropic.com>"'
check allow "plain commit" 'git commit -m "Fix the thing"'
check allow "human co-author" 'git commit -m "x" -m "Co-Authored-By: Dana <dana@example.com>"'
check deny "generated line in a PR body" 'gh pr edit 32 --body "Adds a link.

🤖 Generated with [Claude Code](https://claude.com/claude-code)"'
check deny "generated line in a PR comment" 'gh pr comment 32 -b "Done. Generated with Claude Code"'
check deny "Codex attribution in a commit" 'git commit -m "Fix" -m "Co-Authored-By: Codex <agent@example.invalid>"'
check deny "Antigravity attribution in a PR body" 'gh pr create --title "Fix" --body "Generated with Antigravity"'
check allow "plain PR body" 'gh pr create --title "Add hooks" --body "Adds hooks."'

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
printf 'Adds a link.\n\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\n' >"$tmp/signed.md"
printf 'Adds a link.\n' >"$tmp/plain.md"
printf 'Fix\n\nCo-Authored-By: Claude <noreply@anthropic.com>\n' >"$tmp/msg.txt"
check deny "generated line in a --body-file" "gh pr edit 32 --body-file $tmp/signed.md"
check allow "plain --body-file" "gh pr edit 32 --body-file $tmp/plain.md"
check deny "trailer in a commit message file" "git commit -F $tmp/msg.txt"
check allow "Claude default accepts Git config options" 'git -c commit.template=fixture.txt commit'

(
  export CARETZ_HEADLESS=1
  check deny "headless in-place sed" 'sed -i s/a/b/ README.md'
  check deny "headless in-place Perl" 'perl -pi -e s/a/b/ README.md'
  check deny "headless heredoc to file" $'cat > README.md <<EOF\nprobe\nEOF'
  check deny "headless agent attribution" 'git commit -m "Co-Authored-By: Codex <agent@example.invalid>"'
  check allow "headless plain commit" 'git commit -m "Fix"'
  exit "$fail"
) || exit 1

for path in Makefile scripts/dev-agent.sh; do
  edit_input=$(jq -n --arg path "$path" '{tool_input:{file_path:$path}}')
  interactive=$(CARETZ_HEADLESS=0 bash "$(dirname "$0")/guard-checks.sh" <<<"$edit_input")
  headless=$(CARETZ_HEADLESS=1 bash "$(dirname "$0")/guard-checks.sh" <<<"$edit_input")
  jq -e '.hookSpecificOutput.permissionDecision == "ask"' <<<"$interactive" >/dev/null || exit 1
  [ -z "$headless" ] || exit 1
done

exit "$fail"
