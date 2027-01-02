---
title: "How flows work"
weight: 20
description: "How a flow saves work, uses models, and resumes after an interruption."
---

# How Flows Work

A flow is a registered Go function made of named steps. Research uses one
role to plan questions, one to extract claims and quotes from individual
pages, one to look for gaps, and one to write the report. The flow checks
quotes against the page text, validates citation numbers, and adds source
URLs to the report. Its model roles have no tools. The flow handles
search and fetch under the session's web policy.

| Primitive | What it does |
| --- | --- |
| `Agent` | Run one model role in a fresh child session and validate its typed JSON object. |
| `Do` | Run a Go function and save the result. |
| `Each` | Run work for several items in parallel, three at a time by default. Stable item IDs keep saved steps associated with the right item. |
| `Human` | Pause for a user answer and free the background slot. Place questions outside `Each`. |
| `Scope` | Prefix step keys so rounds and other repeated sections have separate saved steps. |

The flow saves steps and answers as events in its own session. On resume,
it runs the Go function from the start, returning saved results where the
step's input still matches. For an `Agent` step, the role settings are
part of that input. Values larger than 16 KB are saved as separate files
and checked on reuse. A missing or changed file makes the step run again.

Flows share background slots with subagents. The main session can keep
working while a flow runs.
For the model's controls, see [Flow tools](../tools/_index.md#flow-tools).
