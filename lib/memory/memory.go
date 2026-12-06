// Package memory is the contract between caretz and a memory backend: the
// store behind the notes that every new session starts with.
//
// Caretz decides when memory is on, works out each session's Scope, renders
// the recalled notes into the system prompt, checks every change for secrets,
// and turns the Memory tool's calls into Ops. A Store decides how notes are
// kept: their format, their limits, and how changes are made safe when
// several sessions write at once. The default store, in package files, keeps
// two Markdown files per scope; an embedder passes its own Store to try a
// different one.
package memory

import (
	"context"
	"errors"
)

// Scope names one memory set. Stores choose how to keep it.
type Scope struct {
	// Project is a stable key for the project. Every worktree of a git
	// repository, and every folder inside it, has the same key.
	Project string
	// Bot is the peer bot whose memory this is; "" for normal sessions. A
	// bot's memory is separate from the project's and from other bots'.
	Bot string
	// Workspace is the session's workspace directory, for stores that want
	// it. Several workspaces can share one Project.
	Workspace string
}

// Target is the part of a memory set an Op changes.
type Target string

const (
	// TargetUser is how the user likes to work.
	TargetUser Target = "user"
	// TargetProject is facts about the project.
	TargetProject Target = "project"
)

// Action is what an Op does.
type Action string

const (
	// ActionAdd adds a new entry.
	ActionAdd Action = "add"
	// ActionReplace replaces the entry matching Match with Text.
	ActionReplace Action = "replace"
	// ActionRemove removes the entry matching Match.
	ActionRemove Action = "remove"
)

// Op is one change to memory, from the Memory tool or a background review.
type Op struct {
	Action Action
	Target Target
	// Section groups entries, such as "Gotchas". A store may ignore it.
	Section string
	// Text is the new entry for add and replace.
	Text string
	// Match is a piece of text that identifies exactly one existing entry,
	// for replace and remove.
	Match string
}

// Recall is a memory set rendered as text for the system prompt, in the
// store's own format. An empty field is left out of the prompt.
type Recall struct {
	User    string
	Project string
}

// Store keeps memory sets.
type Store interface {
	// Recall returns scope's memory as it is now. A session calls it once,
	// when it starts.
	Recall(ctx context.Context, scope Scope) (Recall, error)
	// Apply makes every change in ops, or none of them. An error wrapping
	// ErrRejected is shown to the model so it can fix the change and try
	// again; any other error is a failure of the store.
	Apply(ctx context.Context, scope Scope, ops []Op) error
}

// ErrRejected marks a change the store refuses as given: no entry matches,
// several do, or the memory would grow past its limit. Wrap it with a message
// that tells the model what to do instead.
var ErrRejected = errors.New("memory change rejected")

// Files is implemented by stores that keep memory in files a person can open.
// `caretz memory path` and `caretz memory edit` need it.
type Files interface {
	// Paths returns the files that hold scope's user and project memory.
	Paths(scope Scope) (user, project string)
	// ProtectedRoots are folders the agent's file tools and sandboxed
	// commands must not reach, so memory changes only through the store.
	ProtectedRoots() []string
}

// Limits is implemented by stores that cap the size of memory, so the
// background review can see how full it is and merge entries before an add
// is refused.
type Limits interface {
	// Limits returns the user and project caps for scope, in characters.
	Limits(scope Scope) (user, project int)
}
