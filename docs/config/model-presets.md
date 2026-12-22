---
title: "Model presets"
weight: 11
description: "One model, several setups: thinking level, sampling, server options."
---

# Model Presets

Give one model several names with different settings: a quick-thinking
preset for chat, a thorough one for coding, both served by the same model.
Each entry under `models` is a preset. Its key is the name you pick, and
`model` is the ID sent to the server:

```json
{
  "activeModel": "local/qwen-chat",
  "provider": {
    "local": {
      "local": true,
      "options": {
        "baseURL": "http://127.0.0.1:8080/v1"
      },
      "models": {
        "qwen": {
          "limit": { "context": 128000 }
        },
        "qwen-chat": {
          "model": "qwen",
          "reasoning": "low",
          "reasoningReplay": "off",
          "params": { "temperature": 0.7, "max_tokens": 8192 },
          "limit": { "context": 128000 }
        },
        "qwen-code": {
          "model": "qwen",
          "reasoning": "high",
          "reasoningReplay": "all",
          "reasoningReplayBudget": 4096,
          "limit": { "context": 128000 }
        }
      }
    }
  }
}
```

Presets work anywhere a model ref does: `/models local/qwen-code`,
`--model local/qwen-chat`, subagents, goal roles, schedules, and
`modelRules`. A resumed session goes back to the preset it used.

`reasoning` is sent as `reasoning_effort` (or `reasoning.effort` with the
Responses protocol). `--reasoning` and `/models … reasoning=` still replace it
for a run or session. `params` adds any other top-level request field your
server understands, such as sampling settings, `max_tokens`, or
`chat_template_kwargs`, and is sent with every request to that preset. Run
with `-v` to see which params a session sends.

## Keep Thinking Across Tool Calls

`reasoningReplay` controls how much thinking a model receives
back at the same endpoint and model ID. Choose a value for each preset.

- `current-turn` keeps thinking across tools until your next message. This
  is the default for most models. A message you type after stopping a turn,
  such as "continue", carries on that turn and keeps its thinking.
- `all` keeps thinking across turns and session resumes while the messages
  are in context. This is the default for DeepSeek.
- `off` disables replay. Use it if your server rejects reasoning in requests
  or you want to free context space for more conversation.

Replay works with Chat Completions and the Responses API. On the Responses
API, Caretz adds `reasoning.encrypted_content` to `include` when replay is on,
keeps any other requested entries, and sends `store: false` by default. To
override storage, set `"params": { "store": true }` on the model. With replay
off, Caretz sends `include` and `store` as configured. Sign in with ChatGPT
defaults to `store: false` in either mode.

Subagents, bots, goal roles, and scheduled runs use the settings of their
selected models.

Set `reasoningReplayBudget` to a positive token count to cap replay. It limits
the past thinking sent back, not how much the model thinks. When thinking
exceeds the cap, Caretz drops the oldest reasoning until at most half the
budget remains, keeping the newest entry even if it exceeds the budget by
itself. By default, replay has no separate cap. DeepSeek with `all` requires
the full reasoning history and rejects a budget.

When a provider has `"local": true` and the model ID contains `qwen`, Caretz
automatically adds `chat_template_kwargs.preserve_thinking` with replay on.
This keeps thinking available after a loop-guard note. To disable the
template option, set `"params": { "chat_template_kwargs": { "preserve_thinking": false } }`
on the model. Other template parameters are preserved.

## Rules

- `params` can't set fields caretz builds itself: `model`, `messages`,
  `input`, `instructions`, `tools`, `stream`, `stream_options`, and
  `prompt_cache_key`. Use `reasoning` for `reasoning` and `reasoning_effort`.
  Config loading fails if `params` contains any of them. The `store` setting
  in `params` is available for Responses models.
- Params belong to the preset. A raw `--model qwen` or `OPENAI_API_MODEL`
  sends none.
- Keep an entry keyed by the plain model ID (`qwen` above) when other config
  names the model by its ID. Without one, `local/qwen` matches every preset
  that uses `qwen` and fails with an error that names them.
- A config root or the home config may set `params`. A workspace
  `.caretz/config.json` can't, because it can't define providers.
- Unknown fields are passed through unchecked. A server may ignore them or
  reject the request, so check your server's docs for what it accepts.
