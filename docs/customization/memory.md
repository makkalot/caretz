---
title: "Memory"
weight: 35
description: "Notes about you and your project that every new session starts with."
---

# Memory

Memory gives every new session the notes from earlier ones: how you like to
work, and what's true about the project. You don't have to repeat "run the
Linux sandbox tests too" or "keep answers short" in each conversation.

Memory is off until you turn it on. Turn it on for one run:

```sh
caretz --memory
```

or for every session, in `~/.config/caretz/config.json`:

```json
{
  "profiles": {
    "general": {
      "memory": { "enabled": true }
    }
  }
}
```

`--no-memory` turns it off for one run. A workspace `.caretz/config.json` can
turn memory off but not on, so a repository you clone can't switch it on.

## What Caretz Remembers

Each project has two Markdown files:

- `user.md`: how you like to work in this project.
- `memory.md`: facts about the project, such as how to run tests, decisions,
  and work in progress.

Each memory is one bullet, ending with the date it was written:

```text
# Project memory

## Build and test

- Sandbox changes need both make test-sandbox-darwin and make test-sandbox-linux. (2026-12-03)

## Decisions

- Memory lives outside the repository so a clone can't plant it. (2026-12-03)
```

The model reads both files at the start of a session. It treats an entry as a
note that can be out of date, and what you say in the conversation wins over
it.

## How Memory Gets Written

The assistant saves what will matter later with its `Memory` tool: a
preference you state, how to build or test, a decision and its reason. You can
also ask directly:

```text
Remember that sandbox changes need the Linux tests too.
```

It replaces an entry that is wrong or out of date instead of adding another.
A change is saved right away and shows up from the next session on; the
current session keeps the memory it started with.

- Each file has a limit, 2,000 characters for `user.md` and 6,000 for
  `memory.md`. A change that goes over it is refused, and the assistant must
  remove or merge entries first.
- A change that looks like a credential, such as an API key or a private key,
  is refused.
- `--incognito` sessions read memory but never write it. Plan mode keeps the
  `Memory` tool, since memory isn't part of the workspace.

## See and Edit It

```sh
caretz memory show
caretz memory edit --project
caretz memory edit --user
caretz memory path
```

`edit` opens the file in `$VISUAL` or `$EDITOR`. `show` and `path` take
`--user` or `--project` to pick one file, and `--peer NAME` to pick a
[peer bot's](../peers.md) memory.

## Where It Lives

Memory is kept outside the workspace, in
`~/.config/caretz/memory/projects/<project>/`. Every worktree of a git
repository, and every folder inside it, shares the project's memory. The
assistant's file tools and sandboxed commands can't read or change these
folders.

- A peer bot keeps its own memory in a `peers/<name>/` folder of the project's,
  and doesn't see the project's files.
- With `--config-root` or `CARETZ_CONFIG_ROOT`, as a bot host uses, memory
  lives in `<config-root>/memory/` instead.
- A program built on caretz can keep memory somewhere else entirely; see
  [your own memory store](../extending-cli/memory-store.md).
