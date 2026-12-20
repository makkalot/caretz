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

# The other rules.
check deny "sed -i" "sed -i 's/a/b/' f"
check deny "perl -pi" "perl -pi -e 's/a/b/' f"
check deny "agent trailer on a commit" 'git commit -m "x" -m "Co-Authored-By: Claude <noreply@anthropic.com>"'
check allow "plain commit" 'git commit -m "Fix the thing"'

exit $fail
