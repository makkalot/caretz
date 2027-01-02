---
title: "Flows"
description: "Research a question in the background and get a report with checked sources."
---

# Research a Question

Use `/research` when you want Caretz to search the web, check quotes against
the pages they came from, and write a report with citations. The run works in
the background, so you can keep chatting in the same session.

```text
/research How do Go workspaces affect which module versions a build uses?
```

Caretz drafts the questions it plans to look up and pauses for your approval.
When the draft arrives, reply with a slash command:

```text
/flow:answer go
```

Use `stop` to end the research at the approval stage, or give feedback such as
`/flow:answer Focus on version selection in CI` to get a new draft. You can
also approve with `yes` or `approve`. Use `/research --yes QUESTION` to
record the default answer, `go`, automatically. Restarting with
`/flow:restart` asks for approval again.

The report arrives in the chat and the full Markdown is saved as
`report.md` in the run's session folder. Long results are shortened in
chat. The report lists any failed questions. If Caretz finds no
facts backed by checked quotes, it reports a failure.

## Set Up Web Access

Enable both [WebSearch and WebFetch](../tools/web.md) for the session and its
subagents. WebSearch needs a Brave or Tavily key. A profile that disables
either tool for subagents also disables it for research.

The flow uses the usual web providers and public URL checks. Web calls
honor tool permission rules and [tool hooks](../customization/hooks.md).
An `ask` rule blocks a background web call because the run cannot open a
tool permission prompt.

## Research Budget

Each round covers up to five questions and reads up to three search-result
pages per question. If the first round leaves gaps, Caretz can run one more
round. The [`maxPerTurn` search cap](../tools/web.md#limit-searches-per-turn)
applies across the whole run, including resumed attempts. A restart gets a
fresh cap. Each active execution has a 60-minute time limit.

## Approve from an Editor or One-Shot Run

Use `/flow:answer` in the owning session in ACP, especially if your editor
cannot show a question picker. Plain chat goes to the model as usual.

In one-shot mode (`-p`), Caretz waits until the background run finishes or
pauses for input. Use `--yes` inside the slash command to approve up front:

```sh
caretz -p '/research --yes How do Go workspaces affect version selection?'
```

If a one-shot run pauses for approval, reopen the saved session with `-s`
and use `/flow:answer` there. See [Inspect and continue a run](manage.md).
