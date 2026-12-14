---
title: "Permission rules"
weight: 55
description: "Deny or ask before specific commands, files, and sites, with Claude Code's rule syntax."
---

# Permission Rules

Permission rules stop the assistant from running a command or touching a
file you've ruled out, even when the sandbox would allow it: never
`git push`, never read `.env`, ask before `kubectl delete`. Rules use Claude
Code's syntax, so a `permissions` block from Claude Code works as it is
([sharing settings with Claude Code](claude-code.md)).

```json
{
  "profiles": {
    "general": {
      "permissions": {
        "deny": ["Bash(git push *)", "Read(./.env)", "WebFetch"]
      }
    },
    "ops": {
      "permissions": {
        "ask": ["Bash(kubectl delete *)"]
      }
    }
  }
}
```

A denied call doesn't run, and the assistant is told which rule stopped it.
An `ask` rule asks you in the terminal or editor. With `-p`, in schedules,
or in a bot, no one can answer, so it denies. A bare tool name such as
`WebFetch` removes the tool, as `--disable-tool` does.

Rules from every config file and profile add up: a workspace
`.caretz/config.json`, or a profile, can add `deny` and `ask` rules but can't
drop one from your home config. Rules are checked deny first, then ask,
then allow; the first match wins.

## Rules and the Sandbox

The [sandbox](../sandboxing/_index.md) decides what a command *can* do;
rules decide which calls run at all. Caretz doesn't ask before calls the
sandbox allows, so `allow` rules have nothing to skip: they are read but
don't widen the sandbox. `additionalDirectories` is ignored with a warning;
use `--read-root` or `--writable-root`. Matching a command's text is no
security boundary, which Claude Code says too; the sandbox is.

`defaultMode: "plan"` starts the session in plan mode. `default`, `manual`
and `acceptEdits` change nothing, and any other mode, `bypassPermissions`
included, is ignored with a warning: settings never switch the sandbox off.

## Rule Syntax

- `Bash(npm test)` matches that exact command. `*` matches anything:
  `Bash(git push *)` matches `git push` and `git push origin main`.
  `Bash(npm:*)` is the older form of `Bash(npm *)`.
- A command line is split on `&&`, `||`, `;`, `|`, `&`, newlines and
  `$(...)`, and `deny`/`ask` match any part. Leading `timeout`, `nohup`,
  `nice`, `env`, `VAR=value` and similar are removed first, so
  `FOO=1 timeout 30 git push` still matches `Bash(git push *)`.
- `Read(./.env)` is relative to the working directory, `Read(/src/**)` to
  the project root, `Read(~/secrets/**)` to your home, and
  `Read(//etc/hosts)` is an absolute path. `Read` rules also cover `Grep`,
  `Glob` and `LS` when they start inside the denied path; `Edit` rules
  also cover `Write`. A path rule also
  matches a symlink to the path, and on macOS and Windows, where the
  filesystem ignores case, `Read(./.env)` matches `.ENV` too.
- `WebFetch(domain:example.com)` matches one host; `*.example.com` matches
  its subdomains but not `example.com` itself.
- `Agent(reviewer)` matches a subagent by name. `mcp__*` rules are read and
  ignored: caretz has no MCP tools.

## What Path Rules Don't Stop

A path rule checks the path a tool call names, not every file the tool
ends up reading. With `deny: ["Read(./secrets/**)"]`:

| Call | Result |
|---|---|
| `Read secrets/api.key` | denied |
| `Grep KEY` in `secrets/sub` | denied: the search starts inside `secrets/` |
| `Grep KEY` with no path, or in `.` or `secrets` | **not denied**: the search starts above or at `secrets/`, so its matches include `secrets/api.key` |
| `Glob`/`LS` the same way | **not denied**; they show file names, not contents |
| `SendFile`, `LocalImage` on `secrets/api.key` | **not denied**: Read rules don't cover them |
| `cat secrets/api.key` in Bash | **not denied** |

To keep a file from every tool, hide it in the sandbox
([files](../sandboxing/files.md)); a hidden path is unreadable to all of
them.
