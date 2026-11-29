---
title: "Today's date"
weight: 40
description: "The model knows today's date, so it doesn't assume its training year."
---

# Today's Date

Caretz tells the model today's date. It won't assume it's still the year its
training ended. That matters when it picks library versions, works out
certificate expiry, reads "commits from last week", or adds a year to a
web search. No tool call is needed. Ask "what's today's date?" and it knows.

The date goes on the messages themselves, with both your local date and UTC:

```text
<current_date>local: 2026-11-29 Sunday (UTC-08:00), utc: 2026-11-30</current_date>
```

Turn it off for evals or other runs that must send identical requests every
day:

```json
{
  "profiles": {
    "general": {
      "currentDate": false
    }
  }
}
```

## When the Date Is Sent

A stamp is added to the end of a new message, a user message or a tool
result, in these cases:

- the first message of a session, including a resumed one;
- the first message after [compaction](../config/compaction.md), and the
  compaction summary itself;
- the first message after the local or UTC date changes, even in the middle
  of a long turn of tool calls.

Earlier messages are never rewritten, and the system prompt only gets a fixed
note on how to read the tag. The provider's prompt cache keeps working across
midnight. Subagents, `/goal` roles, and scheduled prompts start their own
sessions, so they get the date too.

Caretz removes the tag when it shows you the conversation. It stays in the
session's `context.jsonpl`, which records what the model saw.
