# Claude-compatible hooks and permission rules

## Goal
Run caretz and Claude Code in the same project with **one** `hooks` and
`permissions` config. Caretz reads Claude's settings files, understands the
same JSON shape, sends hook scripts the same stdin JSON, and understands the
same stdout/exit-code replies. A hook written for Claude
(`jq -r .tool_input.command`, exit 2 to block) works unchanged in caretz.

This plan covers the **core**: the in-process hook chain, command hooks, and
permission rules. Using hooks for internal features (loop guard, mode notice,
budget) stays in `plans/maybe/agent-loop-hooks.md`. That plan's `HookChain`
is the base this one builds on.

Claude reference used: code.claude.com/docs/en/hooks, /permissions, /settings,
/sandboxing (read 2026-12-13). Claude's hook surface is large (34 events, 5
handler types) and changes often. We match a subset exactly. For everything
else we parse the config and ignore it with a warning. We don't half-implement
it.

## Where config comes from

| Source | Trust | Read by default? |
|---|---|---|
| `~/.claude/settings.json` | user-owned, trusted | only with `claudeCompat.settings: true` in home config |
| `<ws>/.claude/settings.json` | untrusted (committed) | same switch, plus workspace trust for hooks/allow |
| `<ws>/.claude/settings.local.json` | untrusted (writable by the repo's tooling) | same as above |
| caretz home / `--config-root` `config.json`: `profiles.<name>.hooks`, `.permissions` | trusted | yes |
| caretz `<ws>/.caretz/config.json`: `profiles.<name>.hooks`, `.permissions` | untrusted | yes, with the same trust rule |

- Claude's other keys (`env`, `model`, `statusLine`, `enabledPlugins`, ...) are
  ignored silently. `sandbox` is optional, see Phase 5. Only `hooks`,
  `permissions` and `disableAllHooks` are read.
- Identical handlers from different files run once (Claude dedups the same
  way).

### Placement in caretz config: inside profiles
`hooks` and `permissions` are runtime policy, like `sandbox`, `disabledTools`
and `loopGuard`, so they live in profiles. `loadFile` already rejects
top-level runtime keys ("moved to profiles.general"). The block *inside* is
Claude's shape, so you copy a Claude block one level deeper:

```text
{
  "profiles": {
    "general": {
      "permissions": {"deny": ["Read(./.env)", "Bash(git push *)"]},
      "hooks": {"PostToolUse": [{"matcher": "Edit|Write",
        "hooks": [{"type": "command", "command": "gofmt -w \"$(jq -r .tool_input.file_path)\""}]}]}
    },
    "ops": {
      "permissions": {"ask": ["Bash(kubectl delete *)"]}
    }
  }
}
```

Profiles fit real cases: `ops` can add `ask` rules for destructive commands,
and a `ci` profile can add a Stop hook that requires tests to pass.

- **Claude files count as `general`.** `.claude/settings.json` has no
  profiles, so its blocks join the `general` layer from the same scope (user
  file → home layer, project files → workspace layer).
- **Merging differs from other profile fields.** Today a profile list
  *replaces* the inherited one (`mergeProfile`: `readRoots`, `disabledTools`),
  and an empty list clears it. For `permissions.deny/ask/allow`,
  `additionalDirectories` and hook matcher groups, that would let a workspace
  `.caretz/config.json` or a profile silently drop a home `deny`. So these
  **append** across layers and from `general` into the selected profile, as
  Claude merges across files. Nothing can remove a deny/ask rule. Hooks are turned off only with `disableAllHooks: true`. In a workspace
  layer it takes effect only once that workspace is trusted (see Per-project
  overrides).
### Per-project overrides
A project can **add** rules and hooks. It can't **remove** what home config
sets. Any narrowing is allowed right away; widening needs trust.

| Want in this project | How | Trust needed? |
|---|---|---|
| Extra guard (block or ask for a command or path) | `deny`/`ask` in `.caretz/config.json` or `.claude/settings.json` | no |
| Narrow a home `allow` | add a `deny`/`ask` (deny → ask → allow, first match wins) | no |
| Project hooks (formatter, test gate) | `hooks` in either workspace file | yes |
| Widen (allow `Edit(path)`, a domain, `additionalDirectories`) | `allow` in a workspace file | yes |
| Private, uncommitted changes | `.claude/settings.local.json`, or a `--config-root` dir outside the repo | local: yes. config-root: no (trusted) |
| Different rule set | `"profile": "ops"` in `.caretz/config.json` selects a home-defined profile | no (selects, doesn't define) |
| Turn off home hooks here | `disableAllHooks: true` in a workspace file | yes (Claude allows it from any file; we gate it because a home hook may be a guard) |
| Turn off one home hook here | no per-hook switch (it wouldn't be Claude-compatible). Scope the hook itself with `matcher`/`if`, or check `$CLAUDE_PROJECT_DIR` in the script | — |

The model can write to workspace files, so a model could grant itself
permissions by editing `.caretz/config.json` or `.claude/settings*.json`.
Two guards against that:
- The trust record holds a hash of the widening parts (hooks, allow,
  `disableAllHooks`). An edit, by the model or anyone else, puts the workspace
  back to untrusted until the user confirms the change.
- These files are added to sandbox `ReadOnlyPaths` and denied to the
  `Edit`/`Write` tools by default. A trusted rule can lift this, for example
  while you're writing hooks.

- **Not in profiles:** the `claudeCompat.settings` switch and
  `hooksUnsandboxed` are top-level keys in home or `--config-root` config only,
  like `provider`. Both decide what is loaded or trusted, so `loadFile`
  rejects them in workspace config. The trust records go in
  `~/.config/caretz/trust.json`, not in config.
- Why opt-in for `.claude/` files: someone with existing Claude hooks
  (notifications, `claude`-specific scripts) shouldn't have them start firing in
  caretz by surprise. `.claude/skills` is read by default, but a skill only
  adds a prompt, while a hook runs a program.

### Trust (the main difference from Claude)
Claude holds back hooks until the folder is trusted, and in `-p` it treats the
folder as trusted. Caretz treats workspace config as untrusted (see
`loadFile(..., untrusted)`), so we don't copy the `-p` behavior:

- **Workspace `deny` / `ask` rules** apply right away. They can only narrow
  what runs, so this is safe. This matches Claude.
- **Workspace hooks and `allow` rules** need an explicit trust record:
  `~/.config/caretz/trust.json` keyed by workspace path plus a hash of the
  workspace `hooks` and `permissions.allow` blocks. If the hash changes, caretz
  asks again. The interactive TUI/ACP asks once. `-p`, schedules and subagents
  never ask: untrusted workspace hooks are skipped with a warning, and
  `--trust-workspace-hooks` opts in.
- A trusted workspace hook still runs **sandboxed** (see Execution).

## Hook config shape (matches Claude)
```text
{"hooks": {"<Event>": [{"matcher": "Bash|Edit", "hooks": [
  {"type": "command", "command": "...", "timeout": 60, "if": "Bash(git *)",
   "async": false, "statusMessage": "..."}]}]}}
```
- Matcher: the same rules as Claude. Letters, digits, `_ - , |` and space mean an
  exact name or a list. Any other character makes it an unanchored regex. An
  empty matcher or `*` matches everything.
- `if`: one permission rule (same parser as `permissions`). It is evaluated
  only on tool events.
- Handler `type`s: `command` in v1. `prompt` and `agent` later, run on
  caretz's own model (a natural fit: response `{ok, reason}`). `http` maybe
  later. `mcp_tool` is never supported (caretz has no MCP), so it is skipped
  with a warning.
- `onFailure: "block"` honored. Default timeout 600s (UserPromptSubmit 30s), as in Claude.
- `disableAllHooks: true` honored from any file.
- `once`, `asyncRewake`, `shell: powershell`, `args` (exec form): `args` is
  cheap, so it goes in v1. The rest are ignored with a warning.

## Events

| Claude event | Caretz point | v1? | Notes |
|---|---|---|---|
| `PreToolUse` | before dispatch, after the disabled-tool check | yes | allow/deny/ask/defer, `updatedInput`, `additionalContext` |
| `PostToolUse` | after a successful result | yes | `decision:block`+reason, `additionalContext`, `updatedToolOutput` |
| `PostToolUseFailure` | after an error result | yes | `additionalContext` |
| `UserPromptSubmit` | before the user message is stored | yes | block, `additionalContext` **stored with the message** (resume matching, as for the mode notice) |
| `Stop` / `SubagentStop` | the model returns a final answer | yes | `decision:block` → reason as a user note and the loop continues. Cap of 8, like Claude, plus `stop_hook_active` |
| `SessionStart` | new / resume / compact (`source`) | yes | `additionalContext` → context. `clear`/`fork` if caretz has them |
| `SessionEnd` | session close | yes | notify only, short budget |
| `PreCompact` / `PostCompact` | compaction (`manual`/`auto`) | v2 | stdout becomes summary instructions |
| `Notification` | permission request / question waiting / turn done | v2 | map caretz events → `permission_prompt`, `idle_prompt`, `agent_needs_input` |
| `SubagentStart` | CallSubagent / goal roles | v2 | matcher = agent name |
| `PermissionRequest` | `awaitPermission` before the user is asked | v2 | `decision.behavior` allow/deny answers instead of the user (`Resolver: "hook"`) |
| `PostToolBatch` | after a parallel batch | later | depends on `plans/next/parallel-batched-tool-execution.md` |
| others (`Setup`, `FileChanged`, `Worktree*`, `Elicitation*`, `MessageDisplay`, model switch, ...) | — | no | parsed, warned once |

Exit codes and JSON output follow Claude exactly: 0 means parse stdout if it is
one JSON object. Plain stdout is added as context only for UserPromptSubmit and
SessionStart. Exit 2 means stderr is the reason, and the effect depends on the
event (as in Claude's table). Any other exit code is a non-blocking error unless
`onFailure: block`. Common fields: `continue:false` + `stopReason` ends the turn.
`systemMessage` is shown to the user. Outputs are capped at 10,000 chars.

## Hook input (stdin)
Common fields: `session_id`, `cwd`, `hook_event_name`, `permission_mode`
(`plan` in plan mode, otherwise `default`), `transcript_path`, `prompt_id`
(the turn id). For subagents, also `agent_id` and `agent_type`.

- `transcript_path` points at caretz's `context.jsonpl`. It is **not** Claude's
  transcript format. Hooks that parse the transcript will break. We document
  that rather than fake the format.
- Extra field: `caretz: {tool_name, version}`, so a script can tell which
  client is running it. Env: `CLAUDE_PROJECT_DIR` (for compat) and
  `CARETZ_PROJECT_DIR`, both set to the workspace. `${CLAUDE_PROJECT_DIR}` is
  expanded in `command`.

### Tool names and inputs
Hooks see **Claude's names and input shapes** wherever there is an
equivalent, so matchers and `jq` paths carry over. Matchers and rules also
accept caretz names.

| Caretz | Claude name in hooks/rules | Input translation |
|---|---|---|
| `Bash` | `Bash` | `timeout_seconds` ↔ `timeout` (ms) |
| `Read`, `Write` | same | none (`file_path`, `content` already match) |
| `Edit` | `Edit` | one edit → `{file_path, old_string, new_string, replace_all:false}`. Several → `{file_path, edits:[{old_string,new_string}]}` (old MultiEdit shape) |
| `Grep` | `Grep` | `pattern`, `path` match. Other flags are passed through |
| `Find` | `Glob` | `pattern`, `path` match |
| `Ls` | `LS` | `path` |
| `WebFetch`, `WebSearch` | same | check that `url`/`query` match |
| `CallSubagent` | `Agent` (and `Task`) | `subagent_type` ← agent name, `prompt` |
| `UpdateTasks` | `TodoWrite` | pass-through (shape differs, documented) |
| `AskUser` | `AskUserQuestion` | pass-through |
| `LocalImage`, `SendFile`, `ListTasks` | caretz only | none |

`updatedInput` goes through the reverse translation, then is validated
against the caretz schema. If it doesn't validate, the call is denied with a
reason. It is not passed through as-is. `tool_response` for PostToolUse is the
caretz result text, wrapped as a string. Claude's structured responses
(`{filePath, type}`) aren't reproduced in v1.

## Permission rules

The models differ. **Claude asks by default, and `allow` skips the prompt.**
**Caretz runs anything the sandbox allows, and asks only when the sandbox
refuses.** So we map each rule to its *effect*. We don't copy Claude's prompt
flow.

| Rule | Effect in caretz |
|---|---|
| `deny: ["Bash"]` (bare tool) | tool disabled (same as `disabledTools`) |
| `deny: ["Bash(rm -rf *)"]`, `["Read(./.env)"]` … | built-in PreToolUse policy: deny with a reason the model sees |
| `deny: Read(path)` | also added to sandbox `HiddenPaths` (Claude feeds `denyRead` the same way) |
| `deny: Edit(path)` | also added to sandbox `ReadOnlyPaths` (Claude: `denyWrite`) |
| `deny: WebFetch(domain:x)` | WebFetch tool refuses x. Not added to the Bash network policy in v1 |
| `ask: [...]` | PreToolUse `ask` → `RequestPermission` with new capability `tool_rule` (target = the rule). Non-interactive → deny |
| `allow: Edit(path)` | trusted sources only: add to `writableRoots` (Claude: `allowWrite`) |
| `allow: WebFetch(domain:x)` | trusted sources only: add `x:443`/`x:80` to `networkAllowlist` |
| `allow: Bash(...)`, `Read(...)`, others | no-op: nothing prompts for these. Logged at debug level |
| `additionalDirectories` | trusted sources only: `readRoots` + `writableRoots` (Claude gives them full working-dir access) |
| `defaultMode: plan` | start in plan mode |
| `defaultMode: default/acceptEdits/manual` | no-op |
| `defaultMode: dontAsk` | like `nonInteractivePermissions` (deny instead of asking) |
| `defaultMode: bypassPermissions/auto` | **ignored with a warning**. Settings never turn the sandbox off |

Rule matching follows Claude's order: **deny → ask → allow, first match
wins**. A hook's `allow` doesn't override a deny/ask rule.

Rule syntax we must implement exactly (shared by `permissions` and the hook
`if`):
- Bash: exact, `*` anywhere, `prefix:*` and `prefix *` (which matches the bare
  command too). Compound commands are split on `&& || ; | |& &` and newlines.
  Deny/ask match any subcommand. Wrapper stripping: `timeout time nice nohup
  stdbuf command builtin noglob`, env assignments, and bare `xargs`. We have no
  shell parser in Go today. Candidate: `mvdan.cc/sh/v3/syntax` (a new
  dependency, needs a security review). Matching on text is not a security
  boundary, which Claude also says. The sandbox stays the boundary.
- Read/Edit paths: gitignore-style. `//abs`, `~/`, `/` is relative to the
  settings source (project root for project files, `~/.claude` for user
  files), `./` or bare is relative to cwd, `!` negates. Read/Edit deny also
  covers Grep/Glob/Write.
- `WebFetch(domain:host)`, `*.host`. `Agent(name)`. `Skill(skill:name)`.
  `Tool(param:value)` for deny/ask. `mcp__*` rules are parsed and inert.

## Execution of command hooks
Claude runs hooks unsandboxed with full user rights. Caretz's rule is "no
direct execution paths, use the sandbox". Proposal:

- Run hooks through the same `internal/sandbox` runner as Bash, with the
  session's policy (workspace read/write, network allowlist, env). That covers
  formatters, linters and guards. No escalation prompts, and never offered to
  the model.
- Home/config-root hooks may opt out of the sandbox, but only through caretz
  config (`hooksUnsandboxed: ["<command string>"]` in home config). Claude
  validates its settings schema, so we can't add unknown fields to handlers in
  `.claude/settings.json`. Workspace hooks can never opt out.
- A notification hook that needs the network (`curl` to Slack) needs either
  that host in the allowlist or the home opt-out.
- Matching hooks run in parallel. Results merge with Claude's precedence:
  `deny > defer > ask > allow`. `additionalContext` values are concatenated in
  config order.
- Every run emits audit events (`Hook.Started/Finished`: event, source file,
  command, exit code, duration, decision), so `caretz` session explorer and
  `/hooks` can show them. Hook stdout is never logged in full (it may hold
  secrets).

## Peer bots and subagents
A bot (`mode: peer`) is a long-lived session in its own process. It can pick
up hooks and rules in two ways, and both add to what it inherits:

```text
home general → workspace general → bot's `profile:` → bot frontmatter `hooks:`
```

1. **Through its profile (role-wide).** The bot's existing `profile:` field
   already selects a profile, and that profile's `hooks`/`permissions` are
   added to `general`. Use it for rules a role shares: every `review` bot gets
   `deny: ["Edit", "Write"]` plus a Stop hook that requires a findings list.
   Nothing new is needed beyond the profile placement above.
2. **In the bot's own file (bot-specific).** `hooks:` in agent frontmatter.
   Claude supports the same key in subagent frontmatter, so it's compatible.
   Use it for one bot's own behavior, such as `impl-a` running
   `go test ./pkg/a/...` as its Stop gate.
   - Today's frontmatter parser only takes one-line values plus one level of
     maps (`permission:`). Hooks are three levels deep. Options: extend
     `internal/frontmatter` to nested YAML (a real YAML library, a new
     dependency), or accept a one-line JSON value (`hooks: {"Stop": [...]}`,
     valid YAML flow, so Claude reads it too). Leaning: real YAML, since
     Claude's examples use block style.
   - Per-bot `permissions` in frontmatter are **not** Claude-compatible
     (Claude subagents use `tools`/`disallowedTools`/`permissionMode`). Use
     the profile for rules. Optionally, later, extend caretz's existing
     `permission:` map to take rule strings.

How the events map for a bot:
- A bot is a top-level session, so its turn end fires **`Stop`**, not
  `SubagentStop`. `SessionStart` fires with `source: startup` or `resume`
  (restarting a bot resumes its history).
- An incoming peer message is a turn, so it fires **`UserPromptSubmit`** with
  `prompt` = the message and `caretz.peer.from` = the sender. A hook can block
  or annotate messages, a finer filter than `accept_from`.
- Sending is the `SendMessage` tool (Claude's teammate tool has the same
  name), so `PreToolUse` with matcher `SendMessage` can guard what a bot sends
  and to whom.
- stdin gets `agent_type: <bot name>` (as in Claude subagent contexts) and
  `caretz.peer: {name, from}`, so one script in `general` can branch on which
  bot it runs for.
- `cwd` is the bot's `workspace` dir. `CLAUDE_PROJECT_DIR` stays the main
  workspace, as Claude keeps it fixed across worktrees. The `.claude/settings.json`
  read is the main workspace's.
- The bot's hooks run in **the bot's sandbox**: if `workspace: out/reviewer`
  limits writes, its formatter hook can only write there too.

Trust: `.caretz/agents/*.md` are workspace files, so frontmatter hooks in them
join the workspace trust record (the hash covers them). Agents under
`~/.config/caretz/agents` are trusted. Agent directories are already read-only
to sessions, so a bot can't edit its own hooks.

Subagents (`CallSubagent`) work as in Claude: the parent's hooks also fire
for the child's tool calls (with `agent_id`/`agent_type`). Frontmatter hooks
are active only while the child runs. A child's `Stop` fires as `SubagentStop`.
`SubagentStart` and `SubagentStop` match on the agent name.

## Where it plugs into the loop
- Builds on the `HookChain` from `agent-loop-hooks.md` step 1. Two
  implementations: `permissionRules` (built-in, runs first) and
  `commandHooks` (config-driven).
- New effects beyond that sketch: `PreToolUse` gets `Ask` and `UpdatedInput`.
  `PostToolUse` gets `Block`/`UpdatedOutput`. `Stop` and `SessionStart` are
  added.
- `PreToolUse` runs **before** the sandbox. The existing sandbox-refusal
  approval flow (`AsPermissionError` → `RequestPermission`) runs after it,
  unchanged. A hook `allow` doesn't skip sandbox refusals.
- Hooks are inherited by child sessions. A subagent's `Stop` becomes
  `SubagentStop`.
- `/hooks` lists the loaded hooks by source with their trust state (read-only,
  like Claude's). `/permissions` lists the active rules.

## Compatibility summary
- **Same file, same behavior**: hooks config shape, matchers, `if`, command
  handlers, stdin common fields, exit codes, JSON output for the 8 v1 events,
  deny/ask rules, the Bash/Read/Edit/WebFetch rule syntax.
- **Same file, mapped behavior**: allow rules (they widen the sandbox and don't
  skip prompts), `defaultMode`, tool names (Find→Glob, CallSubagent→Agent),
  Edit input shape.
- **Different on purpose**: hooks run sandboxed; workspace hooks need a trust
  record even in `-p`; `bypassPermissions` is ignored; `transcript_path`
  format.
- **Unsupported**: `mcp_tool`/`http` handlers, MCP rules, most events beyond
  the table, plugin `hooks.json`, skill/agent frontmatter hooks (possible
  later, since caretz already parses that frontmatter).

## Steps
1. `internal/claudecompat` (name TBD): parse `hooks`/`permissions` from Claude
   files and caretz config into one model, with source and trust per entry.
   Warn on unsupported parts. Table-driven tests against JSON copied from
   Claude's docs.
2. Rule matcher (Bash splitting and wrappers, gitignore paths, domains). Fuzz
   it and test it with Claude's documented examples. Decide on the shell parser
   dependency.
3. `HookChain` in the loop (agent-loop-hooks step 1), with no behavior change.
4. `permissionRules` hook: deny/ask → PreToolUse. Bare deny → disabled tools.
   Read/Edit deny → hidden/read-only sandbox paths (macOS+Linux parity tests).
   Trusted allow → roots/allowlist.
5. Command hook runner: sandboxed exec, stdin JSON, tool name/input
   translation, output parsing, timeouts, parallel merge, audit events. v1
   events: PreToolUse, PostToolUse, PostToolUseFailure, UserPromptSubmit, Stop,
   SubagentStop, SessionStart, SessionEnd.
6. Trust store and prompt (TUI/ACP), `--trust-workspace-hooks`, and
   `claudeCompat.settings` switch.
7. e2e stories (fake LLM): PreToolUse exit-2 deny seen by the model; `ask`
   rule prompts, and is denied in `-p`; Stop block continues once, then the cap
   applies; untrusted workspace hook skipped with a warning; Read deny hides the
   file from both the Read tool and `cat`; the same `.claude/settings.json`
   fixture drives all of them.
8. v2: PermissionRequest, Notification, Pre/PostCompact, SubagentStart,
   `prompt` handler on caretz models.
9. Docs: `docs/customization/hooks.md` and `docs/customization/permissions.md`
   (or `sandboxing/rules.md`), plus a "using one config with Claude Code" page.

## Verification
The claim to prove is that **the same `.claude/settings.json` gives the same
result in both tools**, apart from the differences listed above. Five layers,
cheapest first.

### 1. Golden payloads recorded from real Claude Code (the compatibility oracle)
Once, by hand (it needs a Claude login, so not in CI): run `claude -p` in a
scratch repo whose `.claude/settings.json` sets a `cat > $DIR/$EVENT.json`
recorder hook on every v1 event. Prompt it so it uses Bash, Read, Edit (one
edit and several edits), Write, Glob, Grep and WebFetch, gets blocked by an
exit 2, and stops. Commit the captured stdin JSON under
`internal/hooks/testdata/claude/<version>/`.

Done on 2026-12-14 with Claude Code 2.1.346 (34 payloads in
`internal/hooks/testdata/claude/2.1.346/`). That version has no MultiEdit
and fetches the web through a subagent. The recording found, and caretz
now sends: `prompt_id`, `model`, `effort`, `context_window`, `duration_ms`,
`is_interrupt`, Bash's `tool_response` as Claude's object (decided with the
user: Bash only, `stdout` holds the one output stream), and
`run_in_background` for caretz's `background`. Kept as known differences:
other tools' `tool_response` (text), Bash `description`, WebFetch `prompt`,
`background_tasks`, `session_crons`, `agent_transcript_path`.

How it was built:
`scripts/record-claude-hooks.sh` does the run above (scratch repo, recorder
on every v1 event, a Bash hook that blocks with exit 2, `--allowedTools`
rather than skipping permissions) and scrubs `$HOME` and the scratch path.
`TestClaudeGoldenHookInput` (`internal/hooks`) fires each recorded event
through caretz and checks every field Claude sends is there with the same
JSON type. `TestClaudeGoldenToolInputFields` (`internal/tools`) checks each
recorded `tool_input` field has a caretz tool argument under that name.
Both skip without recordings. Differences to keep go in their
`knownDifferences` / `knownToolInputDifferences` table with a reason, and in
`docs/customization/claude-code.md`. A dry run on hand-written payloads in
Claude's documented shape flagged `tool_response` (an object in Claude, text
in caretz), Bash `description`, and Grep's `output_mode` and `-n`; expect
those from the first real recording.

- **Input test**: caretz builds the payload for the same tool call, and the
  test compares it field by field with the golden file. It skips
  volatile values (ids, paths, timestamps) and caretz-only fields
  (`caretz.*`), and checks that every key Claude sends is present with the
  same type.
- **Output test**: a table of hook replies taken from Claude's docs (exit 0
  with JSON, exit 2 with stderr, `permissionDecision` for each value,
  `updatedInput`, `decision:block`, `continue:false`, plain stdout). Each row
  is checked against the effect Claude documents.
- A script, `scripts/record-claude-hooks.sh`, re-records the fixtures when
  Claude ships a new version. A diff in the golden files is the signal that
  Claude changed its format.

### 2. Unit tests (`make test`)
- **Config parsing**: Claude JSON copied from the docs; unsupported
  events/handlers give one warning each; layer merge appends and dedups;
  workspace `allow`/hooks without trust are dropped; a profile can't drop a
  home `deny`; `claudeCompat` and `hooksUnsandboxed` are rejected in
  workspace config.
- **Rule matcher**: every example on Claude's permissions page as a table
  test (`Bash(ls *)` matches `ls` but not `lsof`; compound commands; wrapper
  stripping; `//abs`, `~/`, `/`, `./` and `!` paths; `*.example.com` doesn't
  match the apex). Plus a `go test -fuzz` target that checks the splitter never
  panics and that a deny on a subcommand always denies the whole command.
- **Tool translation**: caretz → Claude → caretz round trip for every mapped
  tool. `updatedInput` that doesn't fit the schema is denied.
- **Merge precedence**: parallel hooks returning allow/ask/deny/defer in every
  order give `deny > defer > ask > allow`.
- **Trust**: the hash changes when hooks/allow/`disableAllHooks` change, and
  not when deny/ask change.

### 3. e2e stories with the fake LLM (`e2e/hooks_test.go`, `e2e/permissions_test.go`)
All run from one shared `.claude/settings.json` fixture. Regenerate the
`.feature` files.
- PreToolUse exit 2: the model sees the stderr reason, and the command didn't run.
- PreToolUse `updatedInput` rewrites a Bash command, and the new one runs.
- `ask` rule: the TUI/ACP shows a prompt; in `-p` it is denied, with an
  audit event.
- PostToolUse `additionalContext` is next to the result in the next request.
- UserPromptSubmit context is stored with the user message and survives resume.
- Stop block: the model continues once, `stop_hook_active` is true on the
  second call, and the cap ends the loop.
- Bots: a bot gets `general` + its profile + its frontmatter hooks, and a
  second bot without them doesn't; a peer message fires `UserPromptSubmit`
  with `caretz.peer.from`; a bot's hook can't write outside the bot's
  `workspace`.
- **Negative stories**: an untrusted workspace hook doesn't run (a marker file
  is absent) and caretz warns; after the model edits `.caretz/config.json` the
  workspace is untrusted again; workspace `disableAllHooks` without trust
  doesn't turn off a home hook; `defaultMode: bypassPermissions` is ignored
  with a warning; a hook can't write outside the workspace or reach a
  non-allowlisted host.

### 4. Sandbox parity (`make test-sandbox-darwin`, `make test-sandbox-linux`)
In `internal/sandbox/conformance_test.go`: a `Read(...)` deny makes the file
unreadable by `cat` (hidden). An `Edit(...)` deny makes it unwritable by
`echo >`. Config files are read-only to Bash. Hooks run with the same
filesystem and network policy as Bash. Same test body on both OSes.

### 5. Manual side-by-side check (before merge, recorded in the PR)
In one repo, with one `.claude/settings.json` (a gofmt PostToolUse hook, a
`Bash(git push *)` deny, a Stop hook that requires `go test` to pass), give
`claude` and `caretz` the same task. Both must format the edited file, refuse
the push with the same reason, and refuse to stop while tests fail. Record the
outputs in the PR description.

Run the `verify` skill before each commit. It selects build, lint, unit,
e2e, sandbox and doccheck from the files changed. A step counts as done
when its layer's tests pass. The feature counts as done when layer 5 matches.

## Implementation status (branch `feat/claude-compatible-hooks`, uncommitted)

Decisions made (2026-12-13): own shell splitter, no `mvdan.cc/sh`; frontmatter
`hooks:` deferred, so bots get hooks through `profile:` for now; first pass is
"core v1" (no sandbox path mapping, no interactive trust prompt, no v2 events).

Done:
- `internal/hooks/`: `shell.go` (command splitter and wrapper stripping),
  `rules.go` (rule parse/match: Bash, Read/Edit paths, WebFetch domain,
  Agent/Task, param form), `names.go` (Claude tool names, input conversion
  and back), `policy.go` (sources, scopes, `Build` with append + trust gate +
  dedup + warnings, `TrustHash`, `RuleDecision`), `trust.go`
  (`~/.config/caretz/trust.json`), `claude.go` (reads `.claude/settings*.json`),
  `engine.go` (stdin payload, parallel run, exit code/JSON reply merge,
  PreToolUse/PostToolUse(Failure)/UserPromptSubmit/SessionStart/Stop/SubagentStop).
- `internal/tools/hook_command.go`: `Registry.RunHookCommand` runs a hook in
  the session sandbox; stdin comes from a private file via `exec <"$CARETZ_HOOK_INPUT"`.
- `internal/agent/hooks.go` + edits in `agent.go`: PreToolUse before dispatch
  (deny → error result, ask → `RequestPermission` with capability `tool_rule`,
  updatedInput), PostToolUse context appended in `<hook-context>`, Stop block →
  stores the answer as an agent message plus a `<hook-feedback>` user message
  and continues (cap 8 per turn), UserPromptSubmit/SessionStart in
  `convertToContextEvent` (now takes ctx; stored-copy matching strips hook
  context), `HookStopError` → recovery reason `hook_stopped`, hooks inherited
  by child/sibling sessions, subagent name sent as `agent_type`.
- `internal/config`: `profiles.*.hooks/permissions/disableAllHooks` collected
  per layer into `Config.PolicySources`; top-level `claudeCompat.settings`
  (home/config-root only); top-level hooks/permissions give a "belongs in a
  profile" error.
- `internal/app/hooks.go` + `runtime.go`/`agent_command.go`/`acp.go`:
  `resolveHooks`, the `--trust-workspace-hooks` flag (trusts and records),
  bare denies → disabled tools, `defaultMode: plan`, workspace Claude settings
  files read-only to the sandbox, `SetHooks` on sessions, peer name →
  `SetHookAgentType`.
- Tests: `internal/hooks/rules_test.go`, `engine_test.go` pass. The fuzz test
  found a panic on an unterminated `$(`; it's fixed in `shell.go`, and the
  failing input is kept as a regression seed in
  `internal/hooks/testdata/fuzz/FuzzSplitCommands/`.

Done on 2026-12-14:
- Build, gofmt, `go test ./...` and `make lint` are clean. `cli_test.go`
  lists `trust-workspace-hooks`.
- The splitter is now linear for long wrapper chains (one tokenize pass in
  `stripWrappers`), and nested substitutions recurse at most
  `maxSubstitutionDepth` (32) levels. Past that, `splitFlat` splits on every
  delimiter, which errs strict (deny matches more). Before the fix, 5k
  characters of `$(` or `nohup` took about 0.5 s; now about 10 ms.
  `TestSplitCommandsLongInputs` covers it. The fuzz harness skips parts
  ending in `:*` (legacy prefix syntax, not literal text). The fuzz
  stalls at 0 execs/sec are engine overhead: every corpus input runs in
  under 1 ms.
- Config tests: `TestLoadPolicySourcesAppendAcrossLayers`,
  `TestLoadClaudeCompatOnlyFromTrustedConfig`,
  `TestLoadRejectsTopLevelHooksAndPermissions`.
- Agent tests (`internal/agent/hooks_test.go`, fake runner through the
  `sessionHooks.runner` seam): deny rule, updatedInput, ask (approved, and
  denied with no one to ask), PostToolUse context, UserPromptSubmit context,
  stored copy reused on retry without rerunning the hook, Stop cap and
  `stop_hook_active`.
- e2e: `e2e/hooks_test.go` (PreToolUse exit 2, PostToolUse context,
  UserPromptSubmit context, Stop continues, hooks from caretz config,
  untrusted workspace hook skipped with a warning, workspace
  `disableAllHooks` can't turn off a config hook, hook sandboxed to the
  workspace, settings file read-only to Bash) and `e2e/permissions_test.go`
  (Bash deny inside a compound command, Read deny, ask denied in `-p`, bare
  deny removes a tool, `bypassPermissions` ignored). The `.feature` files
  are regenerated. Each scenario has its own small settings block instead
  of one shared fixture, so a `.feature` scenario reads on its own.
  Not covered: bot stories, because `caretz.peer` / `agent_type` for peer
  messages isn't sent to hooks yet; the TUI ask prompt (covered in the agent
  unit test); and "model edit makes the workspace untrusted again" (the
  files are read-only to the model, and `TestTrustHash` covers the hash).

- Docs: `docs/customization/hooks.md`, `permissions.md`, `claude-code.md`
  (in the existing customization section, so `docs_groups.yaml` didn't
  change), README list, a paragraph in `customization/_index.md`.
  `make doccheck` passes. `.doccheck` changes: the claude-code page's
  `.claude/settings.json` block is listed as third-party in `run_all.sh`,
  and `internal/hooks/engine.go` is added to the env-var sources in
  `cli_check.py` (it sets `CARETZ_PROJECT_DIR`).

Core v1 committed on 2026-12-14 (rebased onto main after channel memory).

Step 4, path rules into the sandbox (branch `feat/hooks-sandbox-paths`,
stacked on `feat/claude-compatible-hooks`):
- `Policy.SandboxPaths` (`internal/hooks/sandbox_paths.go`): a `Read(...)`
  deny on one path, `dir/**` or `dir/*` becomes a hidden path, and an
  `Edit(...)` deny a read-only path. Wildcard names, bare names (any depth)
  and the filesystem root stay file-tool only, with one startup warning. Ask
  rules aren't mapped. Untrusted workspace denies are mapped too: they only
  narrow.
- `resolveHooks` returns the paths; `runtime.go` adds hidden ones through
  `resolveExtraHiddenPaths` (also hides the symlink-resolved spelling).
  The file tools already check hidden and read-only paths, so SendFile,
  LocalImage and LS are covered for mapped rules (R4-SEC-1), and a search
  over a parent folder can't read them (R4-SEC-2).
- Grep keeps its matches when the only errors are unreadable paths
  (`onlyUnreadablePaths`), with a "[Some paths are protected ...]" notice;
  before this, ripgrep's exit 2 on a hidden folder failed the whole search.
- No sandbox code changed, so no new conformance tests; hidden and read-only
  paths already have parity tests.
- e2e: Read deny hides a folder from `cat` (also a different-case and a
  symlinked spelling), a root Grep/Find skips the folder, Edit deny makes a
  file read-only to Bash. Mutation-checked: each fails with its wiring
  removed.
- Trusted `allow` rules and `additionalDirectories` widening the sandbox:
  dropped (see Decisions).

Follow-ups (branch `feat/hooks-followups`, stacked on step 4), all
committed on 2026-12-14 with verify passing:
- Edit uses Claude's shape: `Edit {file_path, old_string, new_string,
  replace_all}` and a new `MultiEdit`; the old `edits[].old_text` fields fail
  with a hint. The Edit translation in `names.go` is gone.
- Peer messages send `caretz.peer` (and `agent_type`) to hooks. Agent
  frontmatter takes a one-line JSON `hooks:`; config-root agents are trusted,
  workspace `.caretz/agents` ones need `--trust-workspace-hooks` (they're in
  the trust hash). A subagent's `Stop` hooks run as `SubagentStop`.
- `SessionEnd` fires once when a top-level session that had a prompt closes,
  before its sandbox session ends; reason is always `other`.
- `defaultMode: dontAsk` denies approval requests at once (resolver
  `dont-ask`); questions still reach the user.
- The Stop cap counts blocks with no tool call between them;
  `stop_hook_active` stays true for the rest of the turn.
- A `sandbox` block in a Claude settings file is ignored with a warning.
- `runtime.json` stores the session's deny rules. Resuming with a set that
  lacks some warns once (stderr in the CLI, a notice in ACP) and names them;
  the new set is saved, so the next resume is quiet.

Read rules only check the path a call names (review R4-SEC-1/R4-SEC-2,
dismissed for this branch on 2026-12-14). A Grep/Glob/LS that starts at or
above a denied folder, or has no path, still searches its files, and
SendFile/LocalImage aren't covered at all. The gaps are documented under
"What Path Rules Don't Stop" in `docs/customization/permissions.md`. Step 4
(above) closes them for rules that name a path; pattern and bare-name rules
still have them, and the docs say so.

- `continue:false` (PreToolUse, PostToolUse, UserPromptSubmit) is a clean
  stop: the reason goes to the user as a `[hooks]` status (a note in `-p`),
  never to the model; `-p` exits 0, ACP reports `end_turn`, and the stored
  turn ends with the usual interruption so the next prompt continues.

Known gaps, decided and documented: async hook replies never reach the model
(Claude delivers them next turn), and `SessionEnd` always has reason `other`.

## Decisions (were open questions; decided by the user on 2026-12-14)
- **`.claude/settings.json`**: opt-in through `claudeCompat.settings`, as
  built. Not read by default like `.claude/skills`.
- **Hook sandbox**: every hook runs sandboxed, home-config hooks included, as
  built. No unsandboxed switch; a notification hook needs the normal sandbox
  settings (network allowlist) to reach its host.
- **`allow` rules**: stay a no-op, as built. They never pre-approve
  `sandbox_off`, and path/domain allows and `additionalDirectories` don't
  widen the sandbox either (keep the warning). Step 4's "trusted allow →
  roots/allowlist" is dropped.
- **Claude `sandbox` block**: ignored, with a warning; sandboxing stays in
  caretz's `profiles.*.sandbox`. Phase 5 mapping is dropped. (Check that
  `.claude/settings.json` parsing warns about it.)
- **Edit input shape**: change caretz's tools to Claude's shape, so hooks
  need no Edit translation: `Edit {file_path, old_string, new_string,
  replace_all}` plus a separate `MultiEdit {file_path, edits: [{old_string,
  new_string, replace_all}]}`. A call with the old fields
  (`edits[].old_text/new_text`) fails with an error naming the new fields;
  no dual format. Remove the Edit translation in `names.go` and update
  prompts, e2e story helpers (`story.Edits`) and docs.
- **Bot opt-out of inherited hooks**: none. A hook that shouldn't run for a
  bot checks `agent_type` and exits 0.
- **Frontmatter hooks**: one-line JSON `hooks:` in agent frontmatter, parsed
  with the existing reader; no YAML dependency.
- **Resumed session with a different profile**: the profile chosen on resume
  decides hooks and rules (its denies only). Store the session's deny rules
  (or their hash) with the session, and on resume with a different set warn
  once, listing the dropped rules.
- **Trust granularity**: one hash for the whole workspace block, as built;
  any change to hooks, allow rules or `disableAllHooks` needs
  `--trust-workspace-hooks` again.
