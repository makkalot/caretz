---
title: "Compaction budgets"
weight: 40
description: "Tune how much context is kept verbatim and summarized."
---

# Compaction Budgets

The context limit is enough for most setups. Caretz derives the remaining
budgets when they are omitted: it reserves room for the next response, keeps a
recent-history window verbatim, and allocates space for the rolling summary.
Set them explicitly only when the model needs different tradeoffs:

```json
{
  "activeModel": "local/qwen-code",
  "provider": {
    "local": {
      "options": {
        "baseURL": "http://127.0.0.1:8080/v1"
      },
      "models": {
        "qwen-code": {
          "limit": {
            "context": 60000,
            "reservedTokens": 8192,
            "keepRecentTokens": 9000,
            "summaryTokens": 4500
          }
        }
      }
    }
  }
}
```

If a smaller model loses details too early, increase `keepRecentTokens`; if
requests run too close to the server limit, increase `reservedTokens`.

See [Long sessions](../sessions/long-sessions.md) for how compaction works.

## Set the Idle Compaction Threshold

For TUI and ACP sessions, idle compaction is enabled by default at 100,000
conversation tokens. Caretz starts at about 90% of a known cache lifetime.
For example, OpenAI's 30-minute cache gives a 27-minute delay.
Local servers, older OpenAI models, and gateways with unknown cache lifetimes
use a 30-minute delay. Anthropic models compact only when the request uses the
one-hour cache, at about 54 minutes by default.

Set `idleCompaction`, `idleCompactionAfter`, and `idleCompactionMinTokens`
in your home or explicit `--config-root` config for all models, or under a model's `limit` to
override those defaults. For example, these root settings make idle compaction
wait 25 minutes and require 120,000 tokens:

```json
{
  "idleCompactionAfter": "25m",
  "idleCompactionMinTokens": 120000
}
```

Set `"idleCompaction": false` in config to disable it, or use
`--no-idle-compaction` for one run. The matching environment variables are
`CARETZ_IDLE_COMPACTION`, `CARETZ_IDLE_COMPACTION_AFTER`, and
`CARETZ_IDLE_COMPACTION_MIN_TOKENS`. Flags take precedence over environment
variables and config. Use `--idle-compaction-after` and
`--idle-compaction-min-tokens` for temporary threshold overrides. Use a
positive duration and token count. A delay at or beyond a known expiry is
skipped.
