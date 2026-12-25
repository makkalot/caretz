# Review Guidelines

Caretz runs model-written commands on the user's machine. Review in this
order: **Security**, **Sandbox**, **E2E scenarios**, **Design**. A real
finding in the first two always outranks anything below them.

The local `/review` skills read this file from the base branch, the same way
Code Review on GitHub does, so a change can't loosen the rules that judge it.

## Severity

Every finding gets one severity:

- **Important**: must be fixed before merging. Anything in Security or
  Sandbox that can widen what a command, a tool, or the model can reach;
  missing e2e coverage for changed behavior; a new dependency; a layering
  cycle.
- **Nit**: worth fixing, but not blocking. Most Design findings. Report at
  most 5 nits per review, best first.
- **Pre-existing**: a real problem this diff didn't introduce. Mention it
  once, don't block on it, and don't hold the author responsible.

Every Important and Pre-existing finding also goes to a verifier, which
runs the finding's check (see Checks) and gives it one verdict:

- **Confirmed**: the check ran and showed the problem. Only Confirmed
  Important findings block a merge.
- **Plausible**: the finding has no deterministic check, or the check
  couldn't run. It's shown under "Needs a human look", marked **weak** with
  the reason, and doesn't block.
- **Rejected**: the check ran and didn't show the problem, or the code
  disproves it. It's dropped from the report, but kept in the branch review
  log so later rounds don't raise it again.

## Checks

A finding is only as strong as its check. Every Important and Pre-existing
finding comes with one deterministic check that the verifier can run, which
shows the problem now and stops showing it once it's fixed:

- **test**: a small Go test in the affected package that fails on the
  current code, with the failure message you expect. Prefer this for
  behavior: path checks, config loading, approvals, session repair, sandbox
  policy. If an existing test helper or `e2e/story` scenario fits, use it.
- **command**: a read-only command with the output you expect, for
  structure: `go list -deps` for import direction, `grep` / `git grep` for a
  missing parity tag, scenario, or doc row, `go vet`, or `git diff` for
  regenerated files.
- **none**: no deterministic check is possible. Say exactly why (for
  example, it needs the real macOS kernel sandbox, a real model, or depends
  on a timing race). A finding without a check can be Plausible at most, so
  it never blocks.

Checks must be runnable as written, with no placeholders. A test check
fails because of the bug, not because it doesn't compile or is missing
setup. Nits don't need a check, but one helps.

When a Confirmed finding is fixed, its test check is a good start for the
regression test the fix should add.

## Root Causes

When a finding is really a symptom of an older problem:

- Report the older problem as Pre-existing, with a suggested issue: a title,
  what's wrong, why it needs its own fix, and where it lives.
- Link the symptom to it (`Root cause: <id>`). The symptom blocks only if
  this diff makes the older problem reachable or worse, and then the fix
  asked of this PR is the smallest guard, not the full repair.
- Don't ask a PR to fix a pre-existing problem it didn't touch.

## Prevention

A fix removes one bug. A check stops that kind of bug from coming back. After
the fix, every Important and Pre-existing finding also says how the same
mistake would be caught automatically in new code. Pick the first that fits:

1. **Already covered**: name the check, and say why it missed this case. The
   prevention is closing that gap.
2. **ast**: a rule in `internal/codecheck`, which parses our source. Use it
   when the mistake is visible in the code: a call that should go through a
   helper, a caller that skips a step, a registration that's missing. Often it
   is one more function or entry in an existing rule.
3. **Another deterministic check**: a conformance test for every sandbox
   backend, a parity tag, a fuzz test, a doccheck rule, a linter setting.
4. **none**: say why no check can see this kind of mistake.

- Name what it would flag and where it goes. It must flag this finding's code
  before the fix and pass after it.
- It must be deterministic. "Review more carefully" and prompts for a model are
  not checks. Say which correct code it might flag by mistake.
- The regression test for the fix is not prevention: it guards this place, not
  the next one that makes the same mistake.
- Missing prevention never blocks a merge. Add it with the fix when it's small.
  Otherwise put it in the suggested issue.

## Evidence

- Every finding cites `file:line` in the diff, or in code the diff calls.
- Claims about behavior come from reading the code or running it, not from
  names or comments.
- For sandbox claims, check both backends (`*_darwin.go` and `*_linux.go`)
  before saying both behave the same way.
- Say in one sentence why the finding matters to a user. If you can't, drop
  it.
- No findings is a valid result. Don't pad.

## Skip

- `e2e/features/*.feature`: generated by `make e2e-features`. Check that it
  was regenerated, not its wording.
- `go.sum`, `bin/`, and `plans/**` (plans are proposals, not code).
- Formatting that gofmt or golangci-lint already enforce.

## Accepted

Patterns a maintainer decided are not problems. Never report a finding that
matches one. If a change makes an entry no longer true, report that instead,
and quote the entry. Each entry gives the pattern, why it's fine, and who
decided when. Add entries with `/review-triage`, never by hand in a feature
change.

- **SendMessage from plan mode or a read-only session**: a session that
  can't edit may still message peer bots, which act under their own
  `permission`, `workspace`, and `accept_from`. Not a problem because a
  read-only bot is meant to delegate. Still a finding if a message widens
  the receiving bot's limits. (makkalot, 2026-11-30, from R2-SEC-1)
- **GoalAmend in plan mode**: the model may call `GoalAmend` while the
  session is in plan mode, including coordinator profiles with
  `main.plan: true`, and an approved change may resume the goal's build-mode
  roles. Not a problem because how plan mode applies to `/goal` is a
  deliberate grey area while the feature is experimental, and the user
  approves each change. Still a finding if a change can go through without
  that approval. (makkalot, 2026-12-10, from R1-SEC-2)
- **Saved sandbox flags in a workspace session**: resuming with `-s`
  restores sandbox flags from `.caretz/sessions/<adapter>/<id>/runtime.json`,
  which lives in the workspace and could come from a cloned repo. caretz asks
  before applying them in a terminal and skips them without one, also in a
  trusted project. Not a problem because a planted session can't loosen
  anything unless the user agrees to the flags it lists. Still a finding if
  the flags are applied without the prompt. (makkalot, 2026-12-14, from
  R1-SEC-1; made final 2026-12-25, from R1-HUM-1)
- **Writable Investigate delegate in /goal planning**: the planner's
  `Investigate` delegate (`internal/slashcmd/goal_investigate.go`) runs
  Bash, WebFetch and Git in the real, writable workspace before the plan is
  approved, and only its prompt keeps it from editing. Not a problem for now
  because this is an interim design; raise it again once hooks are enabled
  and can guard its writes. Still a finding if another role that runs before
  approval gets a writable workspace. (makkalot, 2026-12-14, from R1-SEC-2)
- **No e2e scenarios for /goal**: `/goal` and its roles (planner, worker,
  verifier, prover, Investigate, GoalAmend) have no e2e scenario, despite
  E2E 1 listing goal-flow behavior. Not a problem because /goal is still
  experimental and changing fast; unit tests in `internal/goal` and
  `internal/slashcmd` cover it. Raise it again when /goal stops being
  experimental. (makkalot, 2026-12-14, from R1-E2E-1)
- **Saved profile in a trusted project's session**: resuming with `-s`
  restores the profile saved in `.caretz/sessions/<adapter>/<id>/runtime.json`
  without asking once the user trusts the project's files, even if they
  skipped its settings question; a looser profile such as `ops` included.
  Not a problem because a project the user trusts is most probably their
  own, and a saved session's profile is the one they chose for it. Still a
  finding if an untrusted project's session can restore a non-default
  profile without asking, or if the saved sandbox flags apply without
  their prompt. (makkalot, 2026-12-25, from R4-SEC-2)
- **Instruction files linking to caretz's own files in a trusted home
  folder**: when the trusted workspace contains caretz's config folder (for
  example caretz runs in `~`), AGENTS.md or another instructions file may
  be a link to `~/.config/caretz/config.json` or `credentials.json`, and
  its contents load into the system prompt. Not a problem because trusting
  the home folder is the user's own choice, and anything there is theirs
  to share with the model. Still a finding if such a link loads from an
  untrusted workspace, or if a link to a target outside the workspace is
  followed. (makkalot, 2026-12-25, from R1-SEC-4)
- **No e2e scenarios for the Git tool**: the built-in `Git` tool
  (`internal/tools/git.go`) has no e2e scenario. Not a problem because the
  tool may be removed once hooks land. Raise it again if the Git tool is
  kept after hooks ship. (makkalot, 2026-12-14, from R1-E2E-2)

## Security

Treat model output, tool output, web pages, file contents, and workspace
config as untrusted input.

1. **Command execution goes through the sandbox.** A new `exec.Command`,
   `os.StartProcess`, or `syscall.Exec` outside `internal/sandbox` is
   Important unless it is a fixed, host-side helper that never takes model
   input (like the existing ones in `internal/chatgptauth`, `internal/herdr`,
   and `internal/app`). Model-chosen commands run only through the sandbox
   runner or the approval flow (`RunApproved`). `internal/codecheck` enforces
   this; check that the reason for each new exception in `command_test.go` is
   true. A host-side program that reads the workspace must not run programs the
   workspace names, as git does with `core.fsmonitor`.
2. **File tools check paths.** Any new file read, write, delete, or list on a
   path the model supplies opens the location returned by the registry's
   `readablePath` / `writablePath`, through `internal/safefile`. Checking a
   path and then opening it by name, or a raw `os.WriteFile`, `os.Remove`, or
   `os.Open` on a model-supplied path, is Important. So is a new exception in
   `internal/codecheck/file_access_test.go` for code that opens a path chosen
   by the model, repository content, or a sandboxed command.
3. **Workspace config stays untrusted.** `.caretz/config.json` comes with the
   repo, so anyone can write it. A new config field that sends data off the
   machine, sets an endpoint or URL, runs a command, refers to a credential,
   or widens the sandbox must be rejected or ignored in the untrusted branch
   of `loadFile` in `internal/config/config.go`, the way `provider` and
   `localImage.endpoint` are, with a test that loads it from a workspace
   config.
4. **Credentials stay in `credentials.json`.** API keys and tokens are read
   only from `credentials.json` (0600) or an explicit flag. They never appear
   in logs at any `-v` level, in error messages, in session events or
   `context.jsonpl`, in tool output sent to the model, or in the sandbox
   environment unless the user passed them with `--sandbox-env`.
5. **In-process network is not sandboxed.** The model API, web search, and
   web fetch run in the caretz process, outside the Bash network policy. A new
   in-process HTTP client that fetches a model-chosen URL must block
   loopback, private, and link-local addresses (like the check in
   `fetchDirectHTTP`), check the address again after redirects, cap
   redirects, and cap the response size.
6. **Approvals can't be steered by the model.** Changes to
   `internal/tools/permissions.go`, `--ask-sandbox-off`, network approval, or
   `/addpath` are Important by default. Check that the prompt shows the real
   command or host and not the model's explanation, that "allow for session"
   matches exactly what was approved, that an unanswered prompt still denies
   after `--permission-timeout`, and that the model can't trigger or learn
   about a rerun before the user approves it.
7. **Content is data, not instructions.** Nothing read from a tool result,
   web page, file, or session history may change policy: network allowlist,
   roots, approvals, profile, or model.
8. **Plan mode stays read-only.** A new tool that changes anything (files,
   processes, network state, sessions, schedules) must report itself as a
   mutation so `--plan` blocks it. Missing that is Important.
9. **No new dependencies.** Caretz depends on almost nothing beyond the
   standard library on purpose (see `docs/dependencies.md`). Any new module
   in `go.mod` is Important. The PR must say why the standard library or
   existing `golang.org/x` modules aren't enough.

## Sandbox

Read [docs/sandboxing/_index.md](docs/sandboxing/_index.md) first: Linux is a
strong boundary, while macOS is a guardrail against mistakes.

1. **Deny by default.** A new capability (a path, a socket, a host, an
   environment variable, a device) starts off and needs an explicit flag,
   profile entry, or approval. Changing a default without updating the
   Defaults table in `docs/sandboxing/_index.md` is Important.
2. **Parity between macOS and Linux.**
   - Behavior both backends share goes in `internal/sandbox/conformance_test.go`.
   - Intentional differences are recorded in `sandboxBehavior`. Tests must
     never branch on `runtime.GOOS`.
   - Every test in a `*_darwin_test.go` or `*_linux_test.go` file has a
     `// parity: <capability>` tag with a counterpart on the other OS, or an
     OS-only entry in `sandboxCapabilities` with a reason.
   - A capability implemented on one OS only, without one of those, is
     Important.
3. **Hidden beats read-only beats writable.** Hidden paths (loaded config
   JSON, other workspaces' session stores) and read-only paths
   (`.caretz/sessions`) can't be overridden by `--writable-root`, `/addpath`,
   or a profile. Check the precedence on both backends.
4. **Policy changes reach running commands.** When roots, masks, network, or
   environment change mid-session, the persistent supervisor is recreated and
   the next command reports that background jobs and temporary state were
   lost. Running with a stale policy is Important.
5. **Plan mode mounts read-only.** `--plan` mounts the workspace and every
   configured root read-only, including roots added by this change.
6. **Minimal environment.** Commands get a minimal environment. Pass-through
   is by explicit name only. New entries in built-in profiles (for example
   `coding`) need a reason, and they must not carry credentials the user
   didn't pass.
7. **The network proxy has no bypass.** Allowlist matching (wildcards, ports,
   `tcp://`) is tested for both match and non-match. A command can't skip the
   proxy by setting `NO_PROXY`, changing `HTTP_PROXY`, or connecting directly,
   except under `--unrestricted-network`.
8. **Escalation detection does both jobs.** Changes in `denial.go` need tests
   that a real refusal is detected, and that a successful command printing
   refusal-like text (`grep` over logs) is not. Keep the documented
   exceptions for Docker, the system bus, and `sudo`.
9. **Docs promise only what the code does.** Don't call the macOS sandbox a
   security boundary. Each documented guarantee must match both backends.
10. **Both suites ran.** The PR's `Verified:` line includes `sandbox-darwin`
    and `sandbox-linux`, or CI ran both. If one is missing, say so.

## E2E scenarios

The e2e suite (`e2e/*_test.go`, the `e2e/story` DSL, and a fake LLM) is how
caretz proves user-visible behavior. A change that alters what the user sees
or what caretz does needs a scenario.

1. **What needs a scenario.** A new or changed CLI flag, slash command, tool,
   tool result, approval prompt, sandbox or network rule, config loading
   rule, session resume or repair, compaction, loop guard, or goal-flow
   behavior. If the diff changes behavior and no `e2e/*_test.go` file
   changed, that is Important. Name the feature file the scenario belongs in.
2. **The right feature.** Add to an existing story when one fits:
   `asking_caretz`, `catching_a_stuck_turn`, `choosing_caretzs_tools`,
   `continuing_earlier_work`, `network_access`, `teaching_caretz_my_project`,
   `working_safely`, `working_with_files`. A new feature needs an "As a / I
   want / So that" line written from the user's side.
3. **Assert outcomes, not internals.** Check what the user sees and what
   happened (`Saw`, `NotVisited`, file contents, exit status), not internal
   function calls or log lines.
4. **Security and sandbox changes need a negative scenario.** Show that the
   blocked thing stays blocked, for example a host that isn't allowlisted
   (`NotVisited`), a path outside the roots, or a prompt left unanswered.
5. **Bug fixes reproduce the bug.** A behavior-changing fix comes with a
   scenario that fails without the fix.
6. **Deterministic.** Scripted fake-LLM turns only: no real network, no
   sleeps, no dependence on scenario order.
7. **Feature files regenerated.** `make e2e-features` was run and the
   `.feature` diff is committed. CI fails otherwise.
8. **Pure refactors.** No scenario is needed, but the PR must say there is no
   behavior change, and existing scenarios must pass unchanged. A refactor
   that edits existing scenario expectations is a behavior change.

## Design

Default severity is Nit. It becomes Important only for an import cycle, a
dependency that points the wrong way, or code that can't be tested without the
real OS, network, or model.

### Dependency Inversion Principle

1. High-level modules should not depend on low-level modules. Both should
   depend on abstractions.
2. Abstractions should not depend on details. Details should depend on
   abstractions.

In caretz terms:

- **Dependencies point inward.** `internal/app` → `internal/slashcmd` →
  `internal/agent` / `internal/goal` → `internal/tools` → `internal/sandbox`.
  An import that goes the other way is Important.
- **`internal/goal` stays pure.** It imports only `lib/eventing` and
  `internal/tasks`. Sessions, subagents, and the sandbox are wired in through
  adapters in `internal/slashcmd/goal*.go`.
- **`internal/sandbox` stays a leaf.** It imports nothing from caretz except
  `internal/turnscope`.
- **Interfaces belong to the consumer.** Define them where they are used,
  with as few methods as the caller needs. Accept interfaces, return concrete
  types.
- **Abstractions hide details.** An interface method shouldn't expose
  `*exec.Cmd`, backend-specific paths, OS flags, or wire formats. Those
  belong in the implementation.
- **Pass dependencies in** through constructors or `context`. Don't reach for
  package-level globals or singletons that tests can't replace.
- Don't add an interface with one implementation and no test seam just to
  satisfy this rule. YAGNI wins.

### KISS

- Prefer plain, straight-line code over a framework, registry, or generic
  helper built for a single use.
- Use generics, reflection, or channels only when plain code would be worse.
- A function over about 80 lines, or nested more than 3 levels, should
  probably be split.
- Reuse the existing path, sandbox, and eventing helpers instead of writing
  near-copies.

### YAGNI

- Flag a flag, config field, parameter, option, or extension point that
  nothing in this change uses.
- Flag code for a future plan. Ideas live in `plans/`, not in code paths
  behind dead branches.
- Flag dead code, commented-out code, and `TODO`s that have no issue or plan.

### Go

- Wrap errors with `%w` and context that names the operation and target.
  Never silently drop an error.
- No `panic` in library code paths.
- Every goroutine has a way to exit, tied to a `context` or a close.
- Pass `context.Context` through anything that blocks or does I/O.
