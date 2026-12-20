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

A `deny` rule on one file, or on a whole folder (`dir/**`), also goes into
the sandbox: `Read(./secrets/**)` hides `secrets/`, and `Edit(./go.mod)`
makes `go.mod` read-only, so `cat` or `echo >` in Bash can't get around
them either.

`defaultMode: "plan"` starts the session in plan mode, and `"dontAsk"`
denies anything that would ask for approval instead of asking; questions the
assistant asks you still come through. `default`, `manual` and
`acceptEdits` change nothing, and any other mode, `bypassPermissions`
included, is ignored with a warning: settings never switch the sandbox off.

A resumed session follows the rules in force now, not the ones it started
with. If that drops a `deny` rule the session had, for example after you
resume it under another profile, caretz warns once and names the rule.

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

The sandbox can hide or protect a path, not a pattern. A `deny` rule with
a wildcard in a name, such as `Read(./**/*.pem)` or `Read(./.env*)`, or a
bare name such as `Read(.env)`, which matches at any depth, only checks the
path a file tool names, and caretz warns about it at startup:

| With `deny: ["Read(.env)"]` | Result |
|---|---|
| `Read .env`, `Read app/.env` | denied |
| `cat .env` in Bash | **not denied** |
| `Grep KEY` over the project | **not denied**: the search starts above `.env` |
| `SendFile`, `LocalImage` on `.env` | **not denied**: Read rules don't cover them |

Write `Read(./.env)` instead to hide that one file everywhere. `ask` rules
stay with the file tools too, since the sandbox can't ask.

A hidden path also hides what's under it from a search: a `Grep` over the
project skips `secrets/` and says some paths were protected. On Linux, a
denied path that doesn't exist yet is hidden once it does
([files](../sandboxing/files.md#protected-paths)).
