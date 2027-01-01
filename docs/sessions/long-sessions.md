---
title: "Long sessions"
weight: 20
description: "Compaction and task tracking keep long work coherent."
---

# Long Sessions

When the context window fills, Caretz summarizes older turns and keeps recent
ones word for word. This can repeat any number of times, and the full history
stays on disk. Check or compact an interactive session directly:

```text
/context
/compact
```

Most users only need to configure the model's real context limit. To tune the
budgets, see [Compaction budgets](../config/compaction.md).

## Compaction While Idle

Leave a long TUI or ACP session open and Caretz can summarize older turns while
you are away. This starts at 100,000 conversation tokens by default and keeps
recent turns verbatim. It reuses the preceding request's prompt prefix, which
can lower summary costs when that prefix is still cached.

Caretz shows `Compacted while idle` with the before and after token counts.
If you send a message during compaction, it waits for the summary and then
sends your message. Opening a saved session starts no timer until a new turn
runs. To turn the feature off for a run, pass `--no-idle-compaction`.

## How Compaction Works

Caretz estimates usage against the configured context window. It reserves room
for the next request and response, then summarizes older complete turns when
space becomes tight.

- [Replayed reasoning](../config/model-presets.md#keep-thinking-across-tool-calls)
  counts toward the context window and the recent-history budget. For encrypted
  Responses API items, Caretz uses the response's reported reasoning tokens.
  Compaction summarizes the conversation and tool activity. Thinking from
  replaced messages stays in the session log.
- A later compaction carries the previous summary forward, together with the
  active request, current task state, and newer conversation.
- During long tool chains, Caretz can summarize completed tool-call boundaries
  while preserving the active user request. When the current task is already
  longer than the recent-history budget (`keepRecentTokens`), it does this
  right away, in one summary request. Earlier turns and the previous summary
  join the new summary, so nothing kept word for word is dropped unsummarized.
- If a provider reports a smaller context limit than configured, Caretz
  rebuilds the summary request against that limit and retries.

This design has supported hours-long local sessions around a 60k context window
during Caretz's development. That is field experience rather than a guarantee:
summary quality, tool calling, server limits, and configured budgets still
matter.

Compaction never deletes the audit history. It appends summary events and
changes the active model view reconstructed from `context.jsonpl`.

## Keep Multi-Step Work on Track

Internal task tracking is enabled by default. For multi-step work, the model can
record the current step, completed work, and a concrete next action. That state
is persisted separately from ordinary conversation messages, restored with the
session, and included as the authoritative work state when Caretz builds a
compaction summary. A task list therefore survives both compaction and restart.

This is especially useful for smaller models: leave tasks enabled for long or
multi-step jobs so progress survives context compression. For a narrow,
single-purpose agent, remove the task tools and guidance with `--no-tasks`.
