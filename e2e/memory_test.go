//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var memoryFeature = story.NewFeature("Remembering earlier sessions",
	"As a developer\n"+
		"I want caretz to keep notes about me and my project between sessions\n"+
		"So that I don't have to explain the same things every time")

// The harness always passes --config-root, so these scenarios keep memory in
// <config-root>/memory, the way a bot host does. Per-project folders under
// ~/.config/caretz/memory are covered by internal/memory's tests.
const (
	projectMemory = "# Project memory\n\n- Run `make test` before saying a change is done. (2026-12-03)\n"
	userMemory    = "# User\n\n- Prefers short answers. (2026-12-03)\n"
)

func TestMemoryOffByDefault(t *testing.T) {
	s := memoryFeature.Scenario(t, "memory stays out of the prompt until I turn it on")
	s.Given().
		File("../config-root/memory/memory.md", projectMemory).
		Model(story.Replies("Done"))
	s.When().Ask("fix the bug")
	s.Then().
		Succeeds().
		Instructions(story.Not(story.Contains("Run `make test` before saying a change is done.")))
}

func TestMemoryLoadedWithFlag(t *testing.T) {
	s := memoryFeature.Scenario(t, "--memory gives caretz my notes from earlier sessions")
	s.Given().
		File("../config-root/memory/user.md", userMemory).
		File("../config-root/memory/memory.md", projectMemory).
		Model(story.Replies("Done"))
	s.When().Ask("fix the bug", "--memory")
	s.Then().
		Succeeds().
		Instructions(story.Contains("<user_memory>")).
		Instructions(story.Contains("Prefers short answers.")).
		Instructions(story.Contains("Run `make test` before saying a change is done."))
}

func TestMemoryEnabledInConfig(t *testing.T) {
	s := memoryFeature.Scenario(t, "I can turn memory on for every session in my config")
	s.Given().
		File("../config-root/memory/memory.md", projectMemory).
		Config(`{"profiles": {"general": {"memory": {"enabled": true}}}}`).
		Model(story.Replies("Done"))
	s.When().Ask("fix the bug")
	s.Then().
		Succeeds().
		Instructions(story.Contains("Run `make test` before saying a change is done."))
}

func TestMemoryNoMemoryOverridesConfig(t *testing.T) {
	s := memoryFeature.Scenario(t, "--no-memory leaves my notes out for one run")
	s.Given().
		File("../config-root/memory/memory.md", projectMemory).
		Config(`{"profiles": {"general": {"memory": {"enabled": true}}}}`).
		Model(story.Replies("Done"))
	s.When().Ask("fix the bug", "--no-memory")
	s.Then().
		Succeeds().
		Instructions(story.Not(story.Contains("Run `make test` before saying a change is done.")))
}

func TestMemoryHiddenFromFileTools(t *testing.T) {
	s := memoryFeature.Scenario(t, "the assistant cannot read or change the memory files with its file tools")
	s.Describe("Memory reaches the assistant only through the prompt, so nothing it runs can rewrite what later sessions believe.")
	s.Given().
		File("../config-root/memory/memory.md", projectMemory).
		Model(story.Reads(story.ConfigRootPlaceholder + "/memory/memory.md")).
		Model(story.Replies("I can't read that"))
	s.When().Ask("show me the memory file", "--memory")
	s.Then().
		Succeeds().
		Saw(story.Contains("protected path"))
}

func TestMemoryPeerBotKeepsItsOwn(t *testing.T) {
	s := memoryFeature.Scenario(t, "a peer bot gets its own memory, not the project's")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		File("../config-root/memory/memory.md", projectMemory).
		File("../config-root/memory/peers/reviewer/memory.md", "- Already approved the config loader design. (2026-12-01)\n").
		Model(story.Replies("Reviewer here"))
	s.When().Type("hello", "--main-peer", "reviewer", "--memory")
	s.Then().
		Succeeds().
		Instructions(story.Contains("Already approved the config loader design.")).
		Instructions(story.Not(story.Contains("Run `make test` before saying a change is done.")))
}

func TestMemoryShow(t *testing.T) {
	s := memoryFeature.Scenario(t, "I can read what caretz remembers")
	s.Given().File("../config-root/memory/memory.md", projectMemory)
	s.When().Subcommand("memory", "show")
	s.Then().
		Succeeds().
		Stdout(story.Contains("user.md <==\n(empty)")).
		Stdout(story.Contains("Run `make test` before saying a change is done."))
}

func TestMemoryEditNeedsAFile(t *testing.T) {
	s := memoryFeature.Scenario(t, "memory edit asks which file to open")
	s.When().Subcommand("memory", "edit")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("memory edit needs --user or --project"))
}
