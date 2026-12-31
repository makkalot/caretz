---
title: "Storage and privacy"
weight: 40
description: "Where sessions live, the event log, adapters, and private history."
---

# Session Storage and Privacy

Keep session history outside the workspace:

```sh
caretz --config-root ../private-caretz-state
```

That root's session data remains hidden even when a broader read or write root
overlaps it. This does not hide history already in `.caretz/sessions`. To share
selected private history, review it and copy the desired material into the
workspace. A config root inside the workspace follows the local read-only
policy; symlinks to external storage remain private. Loaded config JSON files
stay hidden in either case.

`--config-root DIR` or `CARETZ_CONFIG_ROOT` moves `config.json`, `sessions/`, and
config-root agents and skills to `DIR`. `--workspace` changes where the default
`.caretz` root is discovered. `--incognito` keeps the session in memory; it
cannot be resumed after the process exits.

## Adapters

One-shot prompts use the `cli` namespace and interactive sessions use `tui`:

```text
.caretz/sessions/
  cli/<session-id>/
  tui/<session-id>/
  acp/<session-id>/
```

To open a session from another namespace, name its adapter:

```sh
caretz --adapter cli -s 7f31a221
caretz session list --adapter cli
```

`--adapter` requires `-s` when it differs from the mode's default. ACP sessions
are resumed by their ACP client instead. For explore, inspect, repair, and trim,
Caretz finds an ID automatically when it exists in exactly one adapter
namespace; otherwise pass `--adapter TYPE`. These commands read storage
directly, so they do not need model configuration or credentials.

## The Event Log

Caretz records activity as append-only JSON-lines events instead of repeatedly
replacing one large conversation document. Each event has a type, timestamp,
originator, and monotonically increasing version. New activity is cheap to
persist, a session can be reconstructed deterministically after a restart, and
explorers and external applications can consume the same event stream.

```text
.caretz/sessions/cli/7f31a221/
  events.jsonpl     # user-facing and application audit events
  context.jsonpl    # messages and tools used to rebuild model context
  runtime.json      # model, reasoning, profile, and sandbox flags restored with this session
```

The explorer merges the two event logs into one timeline. `runtime.json` keeps
each session on the model and runtime profile it was using, even if another
session changes the workspace defaults. Explicit `--model`/`OPENAI_API_MODEL`
and `--profile`/`CARETZ_PROFILE` selections still override the saved choices
when reopening a session.

It also keeps the sandbox flags you typed: `--allow-docker`, `--allow-loopback`,
`--unrestricted-network`, `--ask-sandbox-off`, `--session-exec`, `--read-root`,
`--writable-root`, `--network-allow`, and `--sandbox-env-file`, with paths
stored absolute. A flag typed again with `-s` replaces its saved value; a list
flag such as `--read-root` replaces the saved list rather than adding to it.
`--sandbox-env` is not saved, because `NAME=value` entries can hold secrets.
`runtime.json` usually sits in the workspace, where a cloned repository could
plant one, so on resume caretz shows the saved flags and asks before turning
them back on. The TUI then lists them under "Sandbox restored from session",
and prompt mode prints a `restored sandbox flags from this session: ...` line
on stderr. Without a terminal nobody can approve, so the saved flags stay off
for that run and caretz prints them for you to type again; they stay saved.
In a project you haven't [trusted](../customization/trust.md), a saved profile
other than your default is asked about the same way. If you skip it, the
session continues with your default profile and saves that instead.

Normal event writes append to both logs.
[Repair](recovery.md) is the deliberate exception.

Go applications can subscribe to these events as they happen; see
[Embedding: sessions](../embedding/sessions.md).
