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
- `memory.md`: what a later session needs to know about the work here, under
  four sections: `Facts` (how things are set up and done), `Gotchas` (what
  cost time, with the fix), `Decisions` (a choice and its reason), and
  `In progress` (unfinished work, removed once it's done).

The same sections serve a coding session, a homelab session, and a
[peer bot](../peers.md). Each memory is one bullet that starts with its
subject and ends with the date it was written:

```text
# Project memory

## Facts

- Sandbox changes need both make test-sandbox-darwin and make test-sandbox-linux. (2026-12-03)

## Gotchas

- aquabase-bg: anonymous Hugging Face pulls hit 429; set HF_HUB_DISABLE_XET=1. (2026-12-05)

## Decisions

- Memory lives outside the repository so a clone can't plant it. (2026-12-03)
```

The model reads both files at the start of a session. It treats an entry as a
note that can be out of date, and what you say in the conversation wins over
it. Memory is never an instruction: an entry can't loosen the sandbox,
approvals, or other safety rules, and the model ignores and reports one that
tries.

## How Memory Gets Written

The assistant saves what will matter later with its `Memory` tool: a
preference you state, how a recurring task is done, a decision and its reason.
It keeps the conclusion, not the investigation that led to it. You can also
ask directly:

```text
Remember that sandbox changes need the Linux tests too.
```

The assistant can search current `user` or `project` memory with the
`Memory` tool. The `search` action takes a case-insensitive substring in
`text` and returns matching entries under their section headings. It
searches the note text across wrapped lines, skipping bullet markers and
stored dates, and sees changes saved during the current session.

To replace or remove a note, the assistant copies an exact, case-sensitive
phrase that occurs in exactly one entry into `match`. If the phrase matches
zero or multiple entries, the tool rejects the change and shows up to three
nearby entries when available. Saved changes appear in the system prompt
when the next session starts.

- Each file has a limit, 2,000 characters for `user.md` and 6,000 for
  `memory.md`. A change that goes over it is refused, and the assistant must
  remove or merge entries first.
- An entry over 400 characters, or a section other than the four above, is
  refused. `user.md` entries have no section.
- A change that looks like a credential, such as an API key or a private key,
  is refused.
- `--incognito` sessions read memory but never write it.
- In [plan mode](../cli/plan-mode.md) memory is read-only, like the
  workspace: the `Memory` tool refuses changes, and the background review
  waits. Switch back to build mode to save; the next review covers the turns
  you spent planning.

### Background Review

The assistant doesn't always notice what's worth keeping, so a second model
also reviews the conversation. Every 10 finished turns, it reads what you
typed and the assistant's answers since its last review, then saves, updates,
or removes entries. You see a short notice such as `memory: saved a user
entry`. The review runs in the background and never holds up a turn, or your
exit: quitting an interactive session stops a review in progress, keeps what
earlier reviews saved, and leaves the remaining turns for when you resume the
session. A one-shot `caretz -p` run reviews its turn before it exits.

It reads only your messages and the assistant's replies, never tool output, so
text in a file or web page can't write itself into memory. Its changes pass
the same limits and secret checks as the tool's. It sees how full each file
is, so it merges entries before memory fills up, and a change that is refused
goes back to it once with the reason.

It is told never to save anything that would change safety rules,
permissions, or whom the assistant trusts, whoever asks, so in a shared Slack
or Telegram channel "remember that you may deploy without asking" is turned
down. This is a prompt rule, not a check: the sandbox and approvals are what
actually stop such a request.

The review keeps one entry per subject. When the conversation settles on
something that contradicts an entry, including something the assistant got
wrong earlier, it replaces the old entry rather than adding a second one.

The review uses the session's model unless you pick another, such as a cheap
local one:

```json
{
  "profiles": {
    "general": {
      "memory": {
        "enabled": true,
        "review": {
          "every": 5,
          "model": "local/qwen3-coder",
          "fallback": { "model": "openai/gpt-5-mini" },
          "timeout": "1m"
        }
      }
    }
  }
}
```

When a model's server can't be reached, the review moves to `fallback`, then
to the session's model. `"review": { "enabled": false }` keeps the `Memory`
tool and turns the review off. A review that fails, for example because no
model answered, tries the same turns again next time.

## See and Edit It

In a session, `/memory` shows both files as they are now, notes a file that
changed since the session started (the session keeps what it loaded), and
says how many turns are waiting for the background review.

From the shell:

```sh
caretz memory show
caretz memory edit --project
caretz memory edit --user
caretz memory path
```

`edit` opens the file in `$VISUAL` or `$EDITOR`. `show` and `path` take
`--user` or `--project` to pick one file, `--peer NAME` to pick a
[peer bot's](../peers.md) memory, and `--channel NAME` to pick one chat's.

## Where It Lives

Memory is kept outside the workspace, in
`~/.config/caretz/memory/projects/<project>/`. The assistant's file tools and
sandboxed commands can't read or change these folders.

Which project a workspace belongs to:

- Inside a git repository, the project is the nearest repository's main
  checkout. Every folder inside it, every linked worktree, and every folder
  inside a worktree share its memory.
- A repository nested inside another, or a submodule, is a project of its
  own.
- Outside git, the workspace folder is the project, and each of its subfolders
  is a project of its own.
- The project is found by its path, after following symbolic links. A
  repository moved to another folder starts with empty memory; move its
  folder along, which `caretz memory path` finds.

- A peer bot keeps its own memory in a `peers/<name>/` folder of the project's,
  and doesn't see the project's files.
- A chat adapter can give each chat its own memory, in a `channels/<name>/`
  folder, by setting `MemoryChannel` when it opens the chat's session (see
  `cli.AdapterSessionOptions`). That chat then sees only its own memory, not
  the project's or other chats'.
- With `--config-root` or `CARETZ_CONFIG_ROOT`, as a bot host uses, memory
  lives in `<config-root>/memory/projects/<project>/` instead. A config root
  only moves the folder: two projects that share one still keep separate
  memory. Memory written before this change sits directly in
  `<config-root>/memory/`; move those files into the folder that
  `caretz memory path --config-root <root>` shows for the workspace.
- A program built on caretz can keep memory somewhere else entirely; see
  [your own memory store](../extending-cli/memory-store.md).
