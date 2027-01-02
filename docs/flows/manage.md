---
title: "Inspect and continue a run"
weight: 10
description: "Find a flow run, inspect its steps, and pick up where it stopped."
---

# Inspect and Continue a Run

Use `/flow` to list runs in the current session. Pick one to see its status,
pending question, and saved step keys. Then inspect a step or retry it:

```text
/flow
/flow 4f2a
/flow:step 4f2a draft-1/plan
/flow:retry 4f2a draft-1/plan
```

| Command | What it does |
| --- | --- |
| `/research [--yes] QUESTION` | Start a [research run](_index.md). |
| `/flow [RUN]` | List this session's runs or show one run's details. |
| `/flow:step RUN KEY` | Show a saved step's input, output, or error. Large values are previewed with their run file name when stored separately. |
| `/flow:answer [RUN] TEXT` | Answer the pending question and continue. |
| `/flow:resume [RUN]` | Continue from saved work. If the run still needs an answer, use `/flow:answer`. |
| `/flow:retry RUN KEY` | Reset a saved step or question and continue. Other completed steps can be reused if their inputs still match. |
| `/flow:restart [RUN]` | Start a fresh run with the original input. The old run stays readable. |
| `/flow:cancel [RUN]` | Cancel an active run. |

Use the full ID or a unique prefix of at least four characters, such as the
displayed short ID. For answer, resume, restart, and cancel, omitting `RUN`
selects the most recently created run in this session. If the first word of
an answer could match a run ID, put `--` before the answer to use the latest
run, for example `/flow:answer -- 4f2a is the version to look up`.

## Continue After an Interruption

Closing the session, using `/clear`, or hitting the run's time limit can
interrupt active work. A run belongs to the session that started it.
`/clear` opens a new session, so reopen the old one before using
`/flow:resume`. You can also resume a cancelled run yourself.

Resume starts from the saved event log and reuses finished steps whose
inputs still match and whose saved files are intact. An unfinished step can
run again. Use restart when you want every step to run again.

Check `/bg` for background work or `/flow RUN` for run details. Progress
also appears in the live status while the run is active. The next message
you send includes the active runs' progress so the model can take it into
account. Step updates stay out of chat. The run delivers its result, a
question, or a failure to the owning session.
