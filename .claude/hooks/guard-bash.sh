#!/usr/bin/env bash
# PreToolUse hook for Bash. Enforces AGENTS.md rules that used to be prose only:
#   - edit files with the edit/write tools, never through the shell
#   - no Co-Authored-By or other agent trailers on commits
# Exit 2 blocks the command and shows the message to Claude.
set -uo pipefail

cmd=$(jq -r '.tool_input.command // ""')

deny() {
  echo "Blocked by .claude/hooks/guard-bash.sh: $1" >&2
  exit 2
}

edit_rule="AGENTS.md: edit files only with the Edit/Write tools so each change can be reviewed."

# sed -i / sed --in-place (also -ni, -Ei, ...)
if grep -Eq '(^|[;&|({[:space:]])sed[[:space:]]+([^|;&]*[[:space:]])?(-[a-zA-Z]*i|--in-place)' <<<"$cmd"; then
  deny "in-place sed. $edit_rule"
fi

# perl -i / -pi / -pie
if grep -Eq '(^|[;&|({[:space:]])perl[[:space:]]+([^|;&]*[[:space:]])?-[a-zA-Z]*i' <<<"$cmd"; then
  deny "in-place perl. $edit_rule"
fi

# heredoc redirected into a file: cat > f <<EOF, cat <<EOF > f, tee f <<EOF.
# Heredoc bodies are dropped before looking for the redirect, so text inside
# one (a commit message mentioning "pr-<n>.html") can't trip the rule; a
# heredoc that only feeds a command, like git commit -F - <<EOF, is allowed.
no_null=$(sed -E 's#[0-9]*>>?[[:space:]]*/dev/null##g; s#[0-9]*>&[0-9]##g' <<<"$cmd")
outside=$(awk '
  delim != "" { line = $0; if (strip) sub(/^\t+/, "", line); if (line == delim) delim = ""; next }
  { print }
  match($0, /<<-?[ \t]*["\047]?[A-Za-z_][A-Za-z0-9_]*/) {
    word = substr($0, RSTART + 2, RLENGTH - 2)
    strip = (substr(word, 1, 1) == "-")
    gsub(/^-|[ \t"\047]/, "", word)
    delim = word
  }' <<<"$no_null")
if grep -Eq '<<-?[[:space:]]*["'"'"']?[A-Za-z_]+' <<<"$outside" &&
   grep -Eq '(^|[^0-9<])>>?[[:space:]]*[^[:space:]&]|(^|[;&|[:space:]])tee[[:space:]]' <<<"$outside"; then
  deny "heredoc written to a file. $edit_rule"
fi

# agent attribution on commits (human Co-Authored-By trailers are fine)
if grep -Eq '(^|[;&|[:space:]])git[[:space:]].*commit' <<<"$cmd" &&
   grep -Eiq 'co-authored-by:[^"'"'"']*(claude|anthropic|openai|copilot|gpt|gemini)|generated with \[?claude' <<<"$cmd"; then
  deny "AGENTS.md: commits are authored as the user only; remove Co-Authored-By and other agent trailers."
fi

exit 0
