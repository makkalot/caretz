---
title: "Sharing settings with Claude Code"
weight: 60
description: "Use the hooks and permission rules in .claude/settings.json in caretz too."
---

# Sharing Settings with Claude Code

If your project already has Claude Code hooks and permission rules, caretz
can read the same `.claude/settings.json`, so both tools format, guard and
check the work the same way. Turn it on once, in
`~/.config/caretz/config.json`:

```json
{
  "claudeCompat": {"settings": true}
}
```

Caretz then reads `hooks`, `permissions` and `disableAllHooks` from
`~/.claude/settings.json`, `.claude/settings.json` and
`.claude/settings.local.json`, and ignores every other key. For example, this
project file blocks pushes and formats edited Go files in both tools:

```json
{
  "permissions": {"deny": ["Bash(git push *)"]},
  "hooks": {
    "PostToolUse": [{"matcher": "Edit|MultiEdit|Write", "hooks": [{"type": "command",
      "command": "f=$(jq -r .tool_input.file_path); case $f in *.go) gofmt -w \"$f\";; esac"}]}]
  }
}
```

`deny` and `ask` rules from a project file apply right away. Its hooks and
`allow` rules wait until you trust them with `caretz --trust-workspace-hooks`
([hooks](hooks.md#where-hooks-come-from)). Claude Code trusts a folder once
for everything; caretz trusts the hooks themselves and asks again when they
change.

The setting is off by default, so hooks written for Claude Code (a desktop
notification, a script that calls `claude`) don't start running in caretz
by surprise. The same blocks also work inside a caretz profile, as
`profiles.<name>.hooks` and `profiles.<name>.permissions`.

## What Differs

- **Hooks run sandboxed.** Claude Code runs hooks with your full user
  rights; caretz runs them in the [sandbox](../sandboxing/_index.md), like
  Bash. A hook that needs the network needs its host allowlisted.
- **`allow` doesn't widen anything.** Caretz doesn't ask before what the
  sandbox allows, so there is no prompt for `allow` to skip
  ([permission rules](permissions.md#rules-and-the-sandbox)).
- **Settings never turn the sandbox off.** `defaultMode: bypassPermissions`
  is ignored with a warning, and so is a `sandbox` block: caretz's sandbox
  is set in its own profiles ([sandboxing](../sandboxing/_index.md)).
- **Fewer events.** Caretz fires `PreToolUse`, `PostToolUse`,
  `PostToolUseFailure`, `UserPromptSubmit`, `Stop`, `SubagentStop`,
  `SessionStart` and `SessionEnd` (always with reason `other`), and runs
  `command` handlers. Other events and handler types
  are skipped with a warning.
- **The transcript differs.** `transcript_path` points at caretz's session
  file, so a hook that parses Claude Code's transcript won't work.
- **Some input fields differ.** Only Bash's `tool_response` is an object
  like Claude Code's; a few fields are missing
  ([what a hook sees](hooks.md#what-a-hook-sees)).
