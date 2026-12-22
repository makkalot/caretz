# Open file tool paths through directory handles

Issue: https://github.com/makkalot/caretz/issues/42. Implemented in
`internal/safefile`.

## Goal

`Read`, `Edit`, `Write`, `Ls`, `LocalImage` and `SendFile` open exactly the
file they checked. Swapping a path component for a link during a call can't
make them leave the allowed folders or reach a hidden or read-only path.

## Before

```text
isPathReadableContext(path)   walks the path as text, rejects links
os.ReadFile(path)             walks the path again and trusts the first walk
```

These tools run in the caretz process, so the check has no OS sandbox behind
it. A background Bash command can change the folders between the two steps.

## What was built

- **Strict paths.** `safefile.Path` walks from a trusted folder with `openat`
  and `O_NOFOLLOW`, one component at a time. The registry's `readablePath` and
  `writablePath` apply the policy and return one; tools open only that.
- **Protected files by identity.** Hidden and read-only paths are compared by
  device and inode while walking. That also covers another letter case on
  macOS and hard links.
- **Contained reads.** `ReadContained` and `WalkDir` use `os.Root` and may
  follow links that stay inside the folder. `/goal` uses them for workspace
  files, where links can be part of the project.
- **Approvals.** A path is checked from the folder that was granted. Using the
  requested file as its own root had skipped the links in between.
- **SendFile.** Senders that implement `OpenFileSender` get the open file.
  Others still get a path and reopen it.
- **Guard.** The file access rule in `internal/codecheck` parses all non-test
  code in `cmd`, `internal`, `lib` and the root package, and fails when a
  function opens or changes files directly without a listed reason. Code that a
  tool handler reaches needs its own, separate exception.

## Decisions

- **Not `os.Root` alone.** It keeps access inside a folder but follows links
  there, so a swapped link could still reach `.caretz/config.json`.
- **Not inside the Bash sandbox.** On Linux, bubblewrap can only mount what
  exists. An approved write to a new file would need its parent mounted, which
  grants too much, or the file created outside the sandbox first. Bash's shared
  session also runs one command at a time and restarts when access is added.
- **A Go test instead of a linter rule.** It needs no new dependency, runs with
  `go test ./...` on every Go change, and keeps the reasons next to the list.

## Still open

- Skills, `AGENTS.md`, settings and subagent definitions are read directly and
  follow links, because people link them on purpose. A repository can use that
  to point one at a file outside the workspace.
- The guard sees which functions open files directly, not which paths, so a
  change inside a listed function needs review. It parses without types: it
  doesn't follow calls through an interface into another package.
- Protecting links and missing paths inside the Linux sandbox (#41).
