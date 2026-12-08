---
title: "Coordinator"
weight: 40
description: "A strong model plans and delegates; subagents make the changes."
---

# A Coordinating Session

Let a strong model coordinate while cheaper subagents do the edits. A
profile's `main` block applies only to the session you talk to; its
subagents get the rest of the profile. This one keeps the session read-only
and without file tools, so the only way to change anything is to delegate:

```json
{
  "profile": "coordinator",
  "profiles": {
    "coordinator": {
      "agents": ["implementer", "reviewer"],
      "main": {
        "plan": true,
        "disabledTools": ["Edit", "Write", "SendFile"],
        "systemPrompt": "You coordinate. Inspect the code, split the work, hand each change to a subagent with CallSubagent, then check what it did."
      }
    }
  }
}
```

Give the workers their own model in their agent files, for example
`.caretz/agents/implementer.md`:

```text
---
description: Make the change the coordinator describes and run the tests.
mode: subagent
model: local/qwen
---
Make exactly the requested change, run the relevant tests, and report the
files you changed and the test results.
```

Run `caretz --profile coordinator`. The session can still read files and run
read-only commands to check the work. `implementer` edits files; an agent
with `plan: true`, such as a reviewer, stays read-only as usual. See
[Subagents](../customization/subagents.md) for agent files.

## Rules

- `main` accepts `plan`, `tools`, `disabledTools`, and `systemPrompt`. A field
  you leave out keeps the profile's value; anything else is a load error.
- When `main.plan` differs from the profile's `plan`, the mode is fixed for
  the session: Shift+Tab does nothing and ACP offers only that mode.
- `--plan`, `--tools`, and `--disable-tool` apply to the session and its
  subagents alike, so `--plan` still keeps every agent read-only.
  `--system-prompt` and `--system-prompt-file` replace `main.systemPrompt`.
- Subagents started by `/goal`, `/bg`, and schedules, and peer bots, get the
  profile without its `main` block.
- `main` is accepted only in `~/.config/caretz/config.json` or a
  `--config-root` config. A workspace `.caretz/config.json` with a `main`
  block fails to load, because it could give the session more access than
  you chose.
