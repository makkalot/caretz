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

# Splits a command into code and data, in one pass.
#   mode=code:    the command with each quoted string ('...', "...", $'...')
#                 replaced by _ and heredoc bodies dropped (<<WORD is kept).
#                 So a commit message or echo that mentions "sed -i", "<<EOF"
#                 or "a > b" can't trip the rules.
#   mode=strings: the contents of each quoted string and heredoc body,
#                 separated by \001, for when they are code (bash -c, eval).
# Quotes inside a heredoc body (an apostrophe) don't open a string, and <<
# inside quotes isn't a heredoc.
scan='
  { buf = buf $0 "\n" }
  END {
    n = length(buf); i = 1; out = ""; strs = ""; nq = 0; qh = 1
    while (i <= n) {
      c = substr(buf, i, 1)
      if (c == "\\") { out = out substr(buf, i, 2); i += 2; continue }
      if (c == "\047") {
        ansi = (i > 1 && substr(buf, i - 1, 1) == "$")
        j = i + 1
        while (j <= n) { d = substr(buf, j, 1); if (ansi && d == "\\") { j += 2; continue }; if (d == "\047") break; j++ }
        strs = strs substr(buf, i + 1, j - i - 1) "\001"
        out = out "_"; i = j + 1; continue
      }
      if (c == "\"") {
        j = i + 1
        while (j <= n) { d = substr(buf, j, 1); if (d == "\\") { j += 2; continue }; if (d == "\"") break; j++ }
        strs = strs substr(buf, i + 1, j - i - 1) "\001"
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
          body = ""
          while (i <= n) {
            k = index(substr(buf, i), "\n")
            line = substr(buf, i, k - 1); i += k
            if (dstrip[qh]) sub(/^\t+/, "", line)
            if (line == delim[qh]) break
            body = body line "\n"
          }
          strs = strs body "\001"
          qh++
        }
        continue
      }
      out = out c; i++
    }
    printf "%s", (mode == "strings" ? strs : out)
  }'

# A command that runs other text as shell code: bash -c "...", sh <<EOF,
# ... | zsh, eval "...". Its quoted strings and heredoc bodies get checked too.
runs_shell='(^|[;&|({[:space:]])(bash|sh|zsh|dash|ksh|eval)([[:space:]]|$)'

check() { # check TEXT DEPTH: deny if TEXT, read as shell code, breaks a rule
  local code no_null s
  code=$(awk -v mode=code "$scan" <<<"$1")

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

  if [ "$2" -lt 3 ] && grep -Eq "$runs_shell" <<<"$code"; then
    while IFS= read -r -d $'\001' s; do
      [ -n "$s" ] && check "$s" $(($2 + 1))
    done < <(awk -v mode=strings "$scan" <<<"$1")
  fi
  return 0
}

check "$cmd" 0

if [ "${1:-}" = --inline-attribution-only ] &&
  [[ "$cmd" == *git*commit* || "$cmd" == *gh*pr* || "$cmd" == *gh*issue* ]]; then
  python3 -I "$(dirname "$0")/git-command.py" inline <<<"$cmd" ||
    deny "Use an inline commit message or GitHub body. This preflight does not read message files."
fi

# agent attribution on commits, PRs, issues and their comments (human
# Co-Authored-By trailers are fine). Text passed in a file (git commit -F f,
# gh --body-file f) is checked too.
authored='(^|[;&|[:space:]])git[[:space:]].*commit|(^|[;&|[:space:]])gh[[:space:]]+(pr|issue)[[:space:]]+(create|edit|comment|review)'
attribution='co-authored-by:[^"'"'"']*(claude|anthropic|openai|codex|copilot|gpt|gemini|antigravity)|generated with \[?(claude|codex|gemini|antigravity)'
if grep -Eq "$authored" <<<"$cmd"; then
  text=$cmd
  while IFS= read -r f; do
    if [ "${1:-}" = --inline-attribution-only ]; then
      deny "Use an inline commit message or GitHub body. This preflight does not read message files."
    fi
    [ "$f" != - ] && [ -f "$f" ] && text+=$'\n'$(cat -- "$f")
  done < <(grep -oE '(--body-file|--file|-F)[= ]+[^[:space:];&|]+' <<<"$cmd" |
           sed -E 's/^(--body-file|--file|-F)[= ]+//; s/^["'"'"']//; s/["'"'"']$//')
  if grep -Eiq "$attribution" <<<"$text"; then
    deny "AGENTS.md: commits and PRs are authored as the user only; remove Co-Authored-By trailers and 'Generated with' lines."
  fi
fi

exit 0
