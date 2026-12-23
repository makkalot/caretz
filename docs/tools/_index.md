---
title: "Tools"
description: "What caretz can do out of the box, and how to add your own tools."
---

# Tools

Tools are how Caretz acts: it reads and edits files, runs commands, searches
the web, and calls anything else you register. You can narrow the set for one
run:

```sh
caretz --tools Read,Grep,Find,Ls -p "explain the request flow"
caretz --disable-tool Bash -p "review this diff without running anything"
```

## Built-in Tools

| Tool | What it does | Available |
| --- | --- | --- |
| `Read`, `Edit`, `MultiEdit`, `Write` | Read and change files in the workspace | Always |
| `Ls`, `Find`, `Grep` | List, find, and search files | Always |
| `Bash` | Run commands in the [sandbox](../sandboxing/_index.md) | Always |
| `UpdateTasks`, `ListTasks` | Track multi-step work | Unless `--no-tasks` |
| `CallSubagent` | Hand a job to a [subagent](../customization/subagents.md) | Always |
| `ListSubagents`, `CancelSubagent` | Track and stop [background subagents](../customization/background.md) | When the session has a subagent |
| `AskUser` | Ask you [multiple-choice questions](../cli/questions.md) | When someone can answer |
| `WebFetch` | Read a public web page | Always |
| `WebSearch` | Search the web | With an API key, see [Web search and fetch](web.md) |
| `LocalImage` | Describe an image with a local vision model | When [configured](local-image.md) |
| `SendFile` | Send a workspace file to the user | In ACP editors and apps that support it |

Interactive sessions also get `RegisterSchedule`, `UpdateSchedule`,
`ListSchedules`, and `RemoveSchedule` for [schedules](../schedules/_index.md),
and, once the session has a goal, `GoalStatus`, `GoalRunCheck`, and
`GoalAmend` to look into a
[paused goal](../goals/steering.md#ask-the-model-about-a-paused-goal), and
`GoalReport` to list what the goal
[decided without you](../goals/unattended.md).
Until then they cost nothing: requests carry only a small, fixed
`SessionTool`, and a note in the conversation describes the goal tools when
a goal starts. Adding them never changes the tool list, so the provider's
prompt cache stays valid.

Tool names are case-insensitive in `--tools` and `--disable-tool`. To keep the
same set every time, put `tools` or `disabledTools` in a
[profile](../profiles/custom-profiles.md).

## Flow Tools

In a saved main session, Caretz announces these deferred tools with a short
list of available flows when you ask about flows or the session has runs.
The model calls them through `SessionTool`. Flow child agents and their
subagents never receive them.

| Tool | What it does |
| --- | --- |
| `FlowStart` | Start a registered flow, such as [research](../flows/_index.md). |
| `FlowStatus` | List this session's runs or inspect one. |
| `FlowStep` | Show a saved step's input, output, or error. |
| `FlowControl` | Answer, resume, retry, restart, or cancel a run. |

With `FlowControl`, answering a pending flow question opens the original
question for you to answer directly. The model cannot supply an answer.
When no question picker is available, use `/flow:answer`.

Only you can pass `--yes` with `/research`. The model can start a flow only
if it declares `AllowModelStart: true`. For flows marked `EditsFiles: true`,
the model asks you before starting, retrying, or restarting. It also needs
your confirmation to resume a run you cancelled. See
[Inspect and continue a run](../flows/manage.md) for the corresponding
slash commands.

## Add Your Own

- [Add tools to the CLI](custom-cli.md): ship your own `caretz` binary with
  extra tools.
- [Add tools to your Go app](custom-go.md): register tools when embedding the
  agent.
