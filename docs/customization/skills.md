---
title: "Skills"
weight: 10
description: "Reusable playbooks loaded only when a task needs them."
---

# Skills

A skill is a folder with a `SKILL.md`. Caretz shows the model each skill's
description and loads the full instructions only when the task matches:

```text
.caretz/skills/
  release-check/
    SKILL.md
    checklist.md
```

```markdown
---
name: release-check
description: Verify a release candidate and produce a concise release report.
---

# Release check

1. Read `checklist.md` from this skill directory.
2. Run the repository's normal verification commands.
3. Report failures with the command and relevant output.
```

The `name` and `description` fields are required, and `name` must exactly
match the containing directory. Invalid skills are skipped and reported in
verbose logs. Put skills for every project in `~/.config/caretz/skills/`.
Skills you already have in `.claude/skills/` or `.agents/skills/` work without
copying; see [Where caretz looks](discovery.md).

## How Skills Load

Caretz initially gives the model a catalog containing each skill's name,
description, and `SKILL.md` path. When the description matches the task, the
model reads the complete skill instructions with the `Read` tool. Disabling
`Read` leaves the catalog visible but prevents loading skill bodies.

Skills are instructions, not executable plugins. Supporting scripts or
templates can live inside the skill directory and are readable because
discovered resource directories are automatically added to the sandbox's
readable roots.

## Review a Caretz Change with Antigravity

From the caretz repository root, run `/review` in Antigravity CLI or pass
it as a headless prompt with `agy -p '/review'`. To select categories and
a comparison base, run `agy -p '/review sandbox design against origin/main'`.
The review covers the current checkout, including uncommitted changes. By
default it compares against the merge base with `origin/main` (or `main`
if `origin/main` is unavailable) and chooses categories from changed paths.

Resume a review conversation from the same checkout. If you switch
checkouts, name the new workspace by absolute path in the prompt, for
example `agy --continue -p '/review workspace /path/to/caretz'`.

Antigravity CLI 1.6.6 discovers `.agents/skills/review/SKILL.md` as `/review`
and uses your configured default model. It shares the Claude Code review
workflow and records each round in `.caretz/reviews/`.

The repository also provides `review-security`, `review-sandbox`,
`review-e2e`, `review-design`, `review-triage`, `verify`, and
`pr-visual-review`. Use a slash before the name in Antigravity and a
dollar sign in Codex. For the shared review workflow, use `$review` in
Codex. Its built-in `/review` runs Codex's own reviewer.

## Run the Repository Guardrails

Use a trusted checkout with Bash, jq, Python 3.10+, Git, and Go installed.
Start Antigravity through the launcher to load the repository hooks and
apply the Claude command rules for that session, including all 65 allows.
The launcher exits if settings conversion fails.

```sh
bash scripts/dev-agent.sh agy
```

Codex loads project config and hooks only when you trust the project.
Approve its hooks in `/hooks` after trusting it.
`.codex/config.toml` selects workspace-write isolation and on-request
approval. Antigravity and Claude ask before edits to protected checks.
Codex blocks those patches by default. When you have approved a change
to the checks themselves, start a separate maintenance session with:

```sh
CARETZ_MAINTENANCE=1 bash scripts/dev-agent.sh codex
```

Maintenance removes the protected-edit hook block. Codex still applies
its regular sandbox and approval policy.

### Headless runs

Set `CARETZ_HEADLESS=1` explicitly when starting an unattended run in an
isolated checkout. Use the launcher so the environment reaches the hooks
and Claude and Antigravity start with the appropriate permission flags.
Print mode alone leaves the interactive rules in effect.

```sh
CARETZ_HEADLESS=1 bash scripts/dev-agent.sh claude -p "Run the requested task"
CARETZ_HEADLESS=1 bash scripts/dev-agent.sh agy -p "Run the requested task"
CARETZ_HEADLESS=1 bash scripts/dev-agent.sh codex exec "Run the requested task"
```

The shared Bash guard and Stop checks still run. The protected-edit
guard steps aside. The Claude launcher loads the repository hooks without
the repository's permission lists. Antigravity skips permission prompts
with its native flag and still honors explicit denies. In Codex, Git
and GitHub commands follow Codex's normal sandbox and approval policy.
An operation that requires approval is refused under `approval_policy = "never"`.
Workspace-write keeps Git metadata read-only. Leave headless Codex
commits and pushes to the maintainer or orchestrator.

For headless Codex, the launcher enables network access in the workspace-write
sandbox so tests can open loopback sockets. This opens all network access,
including external hosts. For both new and resumed runs, it creates a private
directory next to the checkout named `.<checkout-name>-codex-<uid>`. Set
`CARETZ_CODEX_SCRATCH_DIR` to use a different directory whose parent already
exists. Choose a location separate from the checkout with no `.git` entry in
the scratch directory or its ancestors.

The launcher grants the scratch directory write access and sets `TMPDIR` and
`GOCACHE` to its `tmp` and `go-cache` subdirectories. Linux Codex can mount
an empty, read-only `.git` at the writable parent during a run. Memory tests
that search ancestor directories can still see that entry.

Use inline commit messages and GitHub bodies with Antigravity and Codex
so their shell preflight can check attribution without reading files.
The Stop hook runs Go checks with the hook process's permissions. Only
enable it in checkouts where you trust the code and tests it can run.
