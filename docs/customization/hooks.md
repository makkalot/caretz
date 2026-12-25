---
title: "Hooks"
weight: 50
description: "Run your own scripts before and after tool calls, on each prompt, and before caretz stops."
---

# Hooks

Hooks run your own commands at fixed points in a turn: format every file the
assistant edits, block a command you never want run, or keep the assistant
working until the tests pass. The config has the same shape as Claude Code's,
so hooks you already wrote for Claude Code work unchanged
([sharing settings with Claude Code](claude-code.md)).

Format Go files after every edit, in `~/.config/caretz/config.json`:

```json
{
  "profiles": {
    "general": {
      "hooks": {
        "PostToolUse": [{
          "matcher": "Edit|MultiEdit|Write",
          "hooks": [{"type": "command", "command": "f=$(jq -r .tool_input.file_path); case $f in *.go) gofmt -w \"$f\";; esac"}]
        }]
      }
    }
  }
}
```

Each hook gets the event as JSON on stdin and answers with its exit code:
`0` goes on, and `2` blocks, with stderr as the reason the assistant sees.
A Stop hook that won't let the turn end while tests fail:

```json
{
  "profiles": {
    "general": {
      "hooks": {
        "Stop": [{"hooks": [{"type": "command", "command": "[ \"$(jq -r .permission_mode)\" = plan ] && exit 0; go test ./... >/dev/null 2>&1 || { echo 'go test fails; fix it before you stop' >&2; exit 2; }"}]}]
      }
    }
  }
}
```

Stop hooks fire in [plan mode](../cli/plan-mode.md) too, as in Claude Code,
and there the sandbox is read-only, so the assistant can't fix what a check
finds. The example skips plan mode by reading `permission_mode` from its
input; do the same in any Stop hook that runs tests or builds.

Hooks run in the same [sandbox](../sandboxing/_index.md) as Bash: they can
write in the workspace and reach only allowlisted hosts. A notification hook
that posts to a chat service needs that host in the
[network allowlist](../sandboxing/network.md).

## Events

| Event | When | A hook can |
|---|---|---|
| `PreToolUse` | before a tool runs | deny, ask, allow, or rewrite the input (`updatedInput`) |
| `PostToolUse` | after a tool succeeds | add context for the assistant, or replace the output |
| `PostToolUseFailure` | after a tool fails | add context |
| `UserPromptSubmit` | before your message is sent | block it, or add context (plain stdout counts) |
| `Stop` / `SubagentStop` | the assistant gives its final answer | keep it working; twice in a row without a tool call, then the turn ends |
| `SessionStart` | the first prompt of a run (`startup` or `resume`) | add context |
| `SessionEnd` | caretz closes a session that had a prompt | clean up; can't stop it |

Other Claude Code events, and handler types other than `command`, are read
and skipped with a warning. Exit codes and JSON replies follow Claude Code's
hooks reference.

A `PreToolUse`, `PostToolUse` or `UserPromptSubmit` hook that replies
`{"continue": false, "stopReason": "..."}` ends the turn the way pressing
stop does: you see the reason, the assistant doesn't, `-p` exits 0, and your
next message carries on in the same session.

You see what hooks do as `[hooks]` lines: context a hook added, a Stop hook
keeping the assistant working, a hook that failed or replied with a
`systemMessage`. The assistant gets the same text as part of the
conversation. With `--output detailed` there's also a line for every hook
that ran, with its exit code and how long it took. With `-p`, stdout stays
the bare answer and stderr shows only the lines you need to act on: a hook
that failed, a `systemMessage`, or why hooks ended the turn. Add `-v` to see
the rest.

A Stop hook can send the assistant back to work again and again while it
makes tool calls. If the assistant answers twice in a row without one, it
can't change what the hook checks, so caretz stops running Stop hooks for
that turn, ends it, and says so in a `[hooks]` line.

A handler with `"async": true` runs in the background and the turn doesn't
wait for it. Unlike Claude Code, caretz never passes its reply on to the
assistant, so use async hooks only for side effects such as notifications.

## Where Hooks Come From

Hooks in your home config, or in a `--config-root` config, run as written.
Hooks in a workspace `.caretz/config.json` or `.claude/settings.json` come
with the repository, so they don't run until you
[trust the project](trust.md). In a terminal caretz asks; elsewhere, run it
once with the flag:

```sh
caretz --trust-workspace
```

This trusts the project's hooks, `allow` rules, and config as they are now.
If they change, caretz asks again, or skips them with a warning when nobody
can answer. The
assistant can't edit these settings files: they are read-only to its tools.

Hooks from every file add up; a later file can't remove one.
`disableAllHooks: true` turns them all off, but from a workspace file only
once that workspace is trusted. Profiles add hooks too: a hook in
`profiles.ci` runs only with `--profile ci`
([profiles](../profiles/_index.md)).

## Hooks for One Agent

A [subagent or bot](subagents.md) can carry its own hooks, which run only
while it works, on top of the ones it inherits. Write them as one line of
JSON in its frontmatter; Claude Code reads the same line:

```text
hooks: {"Stop": [{"hooks": [{"type": "command", "command": "go test ./pkg/a/..."}]}]}
```

A subagent's `Stop` hooks fire as `SubagentStop`, as in Claude Code. Hooks
in a project's `.caretz/agents` file need trust like the project's other
hooks, and an agent file changed after caretz started keeps its new hooks
off until the next run.

## What a Hook Sees

Hooks see Claude Code's tool names and input fields, so matchers and `jq`
paths carry over: `Find` is `Glob`, `CallSubagent` is `Agent`, and `Edit`
and `MultiEdit` take the same fields as Claude Code's. The input also has a
`caretz` field, so a script can tell which tool runs it. In a bot, a message
from another bot fires `UserPromptSubmit` with `caretz.peer.from` naming
the sender, and `agent_type` names the bot itself. `CLAUDE_PROJECT_DIR`
and `CARETZ_PROJECT_DIR` are set to the workspace. `transcript_path` points
at caretz's own session file, whose format differs from Claude Code's.

The rest of the input follows Claude Code's too (`prompt_id`, `model`,
`effort`, `context_window`, and `duration_ms` after a tool), and a recorded
Claude Code run checks it. Where caretz differs:

- Bash's `tool_response` has Claude Code's fields, but caretz keeps one
  output stream: `stdout` holds everything the command printed, as the
  assistant saw it, and `stderr` is empty. Other tools send their result
  text, where Claude Code sends an object per tool.
- Bash's `tool_input.description` and WebFetch's `tool_input.prompt` are
  never set; caretz's tools don't take them.
- `Stop` has no `background_tasks` or `session_crons`, and `SubagentStop`
  no `agent_transcript_path`.
