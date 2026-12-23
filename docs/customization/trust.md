---
title: "Trusting a project"
weight: 28
description: "Decide which projects may bring their own instructions, skills, agents, and hooks."
---

# Trusting a Project

A repository you just cloned can't steer caretz. Its `AGENTS.md`, skills,
agents, and hooks load only after you trust the project.

Start `caretz` in the project and it lists what the project brings and asks.
Answer yes once and caretz remembers it. To skip the question, for example
before using `-p`, an editor, or a script, pass the flag once:

```sh
caretz --trust-workspace
```

If you skip the question, or nobody can answer it, caretz still runs. It
leaves those files out and names them in a warning. A
[bot](../peers.md) defined by the project doesn't start until you trust it.

## What Trust Covers

| The project's | Asks again |
|---|---|
| `AGENTS.md`, `.caretz/skills`, `.claude/skills`, `.agents/skills`, `.caretz/agents` | Never; later changes load too |
| Any of those that is a link leading outside the project | When the link is new or its target changes |
| [Hooks](hooks.md) and [`allow` rules](permissions.md) | Whenever they change |

`deny` and `ask` rules always apply, because they only restrict caretz. Files
in `~/.config/caretz` and in a `--config-root` are your own and need no trust.

## Linked Skills Folders

You can share one skills folder between projects with a symlink:

```sh
ln -s ~/shared-skills .claude/skills
```

Sandboxed commands can then read the folder the link leads to. The question
shows that folder, and once you agree the link works without asking again.

If the link later leads somewhere else, or a new one appears, caretz asks
about that link and skips it until you agree. So neither a `git pull` nor a
command the assistant runs can swap your skills folder for a link to `~/.ssh`
unnoticed. The same goes for a linked `AGENTS.md`. Links that stay inside the
repository never ask.

## How Trust Is Stored

Trust belongs to the git repository: its subfolders and worktrees are covered
too, with `-p`, in editors, and in the terminal. A submodule or another
repository cloned inside it needs its own. Outside git, trust covers the one
folder you start caretz in. The same goes for a git repository that is your
whole home folder, so that trusting your dotfiles doesn't trust every download.

Decisions are in `~/.config/caretz/trust.json`; remove a project's entry to
stop trusting it. `--trust-workspace-hooks` is the old name of the flag and
does the same.
