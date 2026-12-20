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

# The shell code the command runs, without its data: each quoted string
# ('...', "...", $'...') becomes _, and heredoc bodies are dropped, keeping
# <<WORD. So a commit message or echo that mentions "sed -i", "<<EOF" or
# "a > b" can't trip the rules below. Quotes inside a heredoc body (an
# apostrophe) don't open a string, and << inside quotes isn't a heredoc.
code=$(awk '
  { buf = buf $0 "\n" }
  END {
    n = length(buf); i = 1; out = ""; nq = 0; qh = 1
    while (i <= n) {
      c = substr(buf, i, 1)
      if (c == "\\") { out = out substr(buf, i, 2); i += 2; continue }
      if (c == "\047") {
        ansi = (i > 1 && substr(buf, i - 1, 1) == "$")
        j = i + 1
        while (j <= n) { d = substr(buf, j, 1); if (ansi && d == "\\") { j += 2; continue }; if (d == "\047") break; j++ }
        out = out "_"; i = j + 1; continue
      }
      if (c == "\"") {
        j = i + 1
        while (j <= n) { d = substr(buf, j, 1); if (d == "\\") { j += 2; continue }; if (d == "\"") break; j++ }
        out = out "_"; i = j + 1; continue
      }
      if (substr(buf, i, 3) == "<<<") { out = out "<<<"; i += 3; continue }
      if (substr(buf, i, 2) == "<<") {
        j = i + 2; strip = 0; word = ""
        if (substr(buf, j, 1) == "-") { strip = 1; j++ }
        while (substr(buf, j, 1) ~ /[ \t]/) j++
        if (substr(buf, j, 1) == "\\") j++
        d = substr(buf, j, 1)
        if (d == "\047" || d == "\"") {
          k = index(substr(buf, j + 1), d)
          if (k) { word = substr(buf, j + 1, k - 1); j += k + 1 }
        } else if (d ~ /[A-Za-z_]/) {
          while (substr(buf, j, 1) ~ /[A-Za-z0-9_]/) { word = word substr(buf, j, 1); j++ }
        }
        if (word != "") { nq++; delim[nq] = word; dstrip[nq] = strip; out = out "<<" word; i = j; continue }
        out = out "<<"; i += 2; continue
      }
      if (c == "\n") {
        out = out c; i++
        # skip the bodies of heredocs opened on the line just ended
        while (qh <= nq) {
          while (i <= n) {
            k = index(substr(buf, i), "\n")
            line = substr(buf, i, k - 1); i += k
            if (dstrip[qh]) sub(/^\t+/, "", line)
            if (line == delim[qh]) break
          }
          qh++
        }
        continue
      }
      out = out c; i++
    }
    printf "%s", out
  }' <<<"$cmd")

# sed -i / sed --in-place (also -ni, -Ei, ...)
if grep -Eq '(^|[;&|({[:space:]])sed[[:space:]]+([^|;&]*[[:space:]])?(-[a-zA-Z]*i|--in-place)' <<<"$code"; then
  deny "in-place sed. $edit_rule"
fi

# perl -i / -pi / -pie
if grep -Eq '(^|[;&|({[:space:]])perl[[:space:]]+([^|;&]*[[:space:]])?-[a-zA-Z]*i' <<<"$code"; then
  deny "in-place perl. $edit_rule"
fi

# heredoc redirected into a file: cat > f <<EOF, cat <<EOF > f, tee f <<EOF.
# A heredoc that only feeds a command, like git commit -F - <<EOF, is fine.
no_null=$(sed -E 's#[0-9]*>>?[[:space:]]*/dev/null##g; s#[0-9]*>&[0-9]##g' <<<"$code")
if grep -Eq '<<-?[A-Za-z_]+' <<<"$no_null" &&
   grep -Eq '(^|[^0-9<])>>?[[:space:]]*[^[:space:]&]|(^|[;&|[:space:]])tee[[:space:]]' <<<"$no_null"; then
  deny "heredoc written to a file. $edit_rule"
fi

# agent attribution on commits (human Co-Authored-By trailers are fine)
if grep -Eq '(^|[;&|[:space:]])git[[:space:]].*commit' <<<"$cmd" &&
   grep -Eiq 'co-authored-by:[^"'"'"']*(claude|anthropic|openai|copilot|gpt|gemini)|generated with \[?claude' <<<"$cmd"; then
  deny "AGENTS.md: commits are authored as the user only; remove Co-Authored-By and other agent trailers."
fi

exit 0
