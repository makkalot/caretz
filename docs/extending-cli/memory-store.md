---
title: "Your own memory store"
weight: 40
description: "Keep caretz's memory in a database or service of your own."
---

# Your Own Memory Store

Caretz keeps [memory](../customization/memory.md) in Markdown files by default.
Your executable can keep it anywhere else, such as SQLite or a team service,
and the prompt, the `Memory` tool, and `caretz memory show` all use your store.

A store has two methods: `Recall` returns a scope's memory as text for the
prompt, and `Apply` makes a list of changes. This program wraps the default
Markdown store and logs every change to stderr:

```go
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"

	"github.com/makkalot/caretz/cli"
	"github.com/makkalot/caretz/lib/memory"
	"github.com/makkalot/caretz/lib/memory/files"
)

type loggedStore struct{ *files.Store }

func (s loggedStore) Apply(ctx context.Context, scope memory.Scope, ops []memory.Op) error {
	for _, op := range ops {
		log.Printf("memory %s %s in %s: %q", op.Action, op.Target, scope.Project, op.Text)
	}
	return s.Store.Apply(ctx, scope, ops)
}

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		log.Fatal(err)
	}
	store := files.New(files.Options{Root: filepath.Join(home, ".my-caretz", "memory"), PerProject: true})
	os.Exit(cli.Run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, cli.Options{Memory: loggedStore{store}}))
}
```

Memory is still off until config or `--memory` turns it on.

## What Caretz Does and What the Store Does

Caretz decides when memory is on, works out each session's `memory.Scope`,
wraps the recalled text in the prompt, and refuses any change that holds a
credential, runs over 400 characters, or names a section other than `Facts`,
`Gotchas`, `Decisions` or `In progress` before it reaches your store. Your
store decides the format, the size limits, and how concurrent writers stay
safe.

- `Scope.Project` is the same for every worktree of a repository.
  `Scope.Owner` names whose memory it is inside the project: the zero value
  for the project's own, `memory.Bot(name)` for a [peer bot](../peers.md), or
  `memory.Channel(name)` for one chat of an adapter. Each owner's memory must
  stay apart from the project's and from every other owner's.
- Return an error wrapping `memory.ErrRejected` when a change can't be made as
  given: no entry or several entries match `Op.Match`, or memory would grow
  past a limit. The model sees the message and can retry, so say what to do
  instead. Any other error is reported as a failure of the store.
- Implement `memory.Files` if memory lives in files a person can open. Then
  `caretz memory path` and `edit` work, and the folders `ProtectedRoots`
  returns are hidden from the assistant's file tools and sandboxed commands.
- Implement `memory.Limits` if your store caps memory size. The background
  review then sees how full memory is and merges entries before an add is
  refused.
- Implement `memory.Searcher` to enable the Memory tool's `search` action.
  Search the current entries in the requested scope and target for a
  case-insensitive substring. Return the matching entry text and its section
  when it has one. Preserve the stored text so the model can copy a phrase
  into `match` for an edit.
