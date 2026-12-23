//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var peerBots = story.NewFeature("Running long-lived bots",
	"As a developer\n"+
		"I want specialist bots that keep their own conversation in my project\n"+
		"So that they remember earlier work and can only touch what I allow").InTrustedProject()

const reviewerBot = "---\n" +
	"description: Reviews changes.\n" +
	"mode: peer\n" +
	"workspace: out/reviewer\n" +
	"---\n" +
	"Review changes carefully.\n"

func TestPeerBotRemembersEarlierConversation(t *testing.T) {
	s := peerBots.Scenario(t, "a bot picks up its own conversation every time I start it")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Replies("auth.go skips the expiry check")).
		Model(story.Replies("Earlier you asked me to review auth.go"))
	s.When().
		Talk("reviewer", "review auth.go").
		Talk("reviewer", "what did I ask you before?")
	s.Then().
		Succeeds().
		Stdout(story.Contains("Earlier you asked me to review auth.go")).
		Conversation(story.Contains("review auth.go")).
		Conversation(story.Contains("auth.go skips the expiry check")).
		Instructions(story.Contains(`You are the peer bot "reviewer"`))
}

func TestPeerBotWritesOnlyItsWorkspace(t *testing.T) {
	s := peerBots.Scenario(t, "a bot with its own workspace writes only there")
	s.Describe("The main workspace stays readable to the bot; writing outside its workspace needs my approval.")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Writes("notes.md", "looks good")).
		Model(story.Writes("../../main.md", "overwritten")).
		Model(story.Replies("Saved my notes"))
	s.When().Talk("reviewer", "write down your review")
	s.Then().
		Succeeds().
		File("out/reviewer/notes.md", story.Equals("looks good")).
		Missing("notes.md").
		Missing("main.md").
		Saw(story.Contains("permission approval unavailable"))
}

func TestPeerBotPermissionsStayDenied(t *testing.T) {
	s := peerBots.Scenario(t, "a read-only bot cannot edit files")
	s.Given().
		File(".caretz/agents/reviewer.md",
			"---\ndescription: Reviews changes.\nmode: peer\npermission:\n  edit: deny\n---\nReview, never edit.\n").
		Model(story.Replies("I can only read"))
	s.When().Talk("reviewer", "fix the bug")
	s.Then().
		Succeeds().
		CannotUse("Write").
		CannotUse("Edit")
}

func TestPeerBotWorkspaceOutsideProjectRefused(t *testing.T) {
	s := peerBots.Scenario(t, "a bot from the project cannot claim a workspace outside it")
	s.Describe("Agent definitions can come from a cloned repository, so a bot's workspace must stay inside the project.")
	s.Given().
		File(".caretz/agents/reviewer.md",
			"---\ndescription: Reviews changes.\nmode: peer\nworkspace: ../elsewhere\n---\nReview.\n")
	s.When().Talk("reviewer", "review auth.go")
	s.Then().
		ExitCode(1).
		Stderr(story.Contains("must be inside the main workspace")).
		Missing("../elsewhere").
		RequestCount(0)
}

func TestPeerBotUnknownName(t *testing.T) {
	s := peerBots.Scenario(t, "starting a bot that isn't defined explains where caretz looked")
	s.When().Talk("ghost")
	s.Then().
		ExitCode(1).
		Stderr(story.Contains(`no peer bot named "ghost" is configured`)).
		RequestCount(0)
}

func TestPeerBotSubagentIsNotABot(t *testing.T) {
	s := peerBots.Scenario(t, "a subagent cannot be started as a bot")
	s.Given().
		File(".caretz/agents/reviewer.md", "---\ndescription: Reviews changes.\nmode: subagent\n---\nReview.\n")
	s.When().Talk("reviewer")
	s.Then().
		ExitCode(1).
		Stderr(story.Contains("set mode: peer")).
		RequestCount(0)
}

func TestPeerBotsAnswerMessagesFromMySession(t *testing.T) {
	s := peerBots.Scenario(t, "I hand work to a bot and its answer comes back to my session")
	s.Describe("The bot doesn't have to be running when I message it: the message waits until it starts, and the answer waits until I reopen my session.")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Messages("reviewer", "check auth.go for the expiry bug")).
		Model(story.Replies("I've asked the reviewer")).
		Model(story.Replies("auth.go skips the expiry check").As("reviewer")).
		Model(story.Replies("The reviewer found that auth.go skips the expiry check"))
	s.When().
		Type("get auth.go reviewed").
		BotAnswers("reviewer").
		ReopenUntil("The reviewer found that auth.go skips the expiry check")
	s.Then().
		Succeeds().
		CanUse("SendMessage").
		Request(3).User(story.Contains("check auth.go for the expiry bug")).
		Request(3).User(story.Contains("from root")).
		Request(4).User(story.Contains("[Reply from peer bot reviewer")).
		Request(4).User(story.Contains("auth.go skips the expiry check"))
}

func TestPeerBotRefusesSendersItDoesNotAccept(t *testing.T) {
	s := peerBots.Scenario(t, "a bot only takes messages from the senders it accepts")
	s.Given().
		File(".caretz/agents/reviewer.md",
			"---\ndescription: Reviews changes.\nmode: peer\naccept_from: planner\n---\nReview.\n").
		Model(story.Messages("reviewer", "check auth.go")).
		Model(story.Replies("The reviewer won't take my messages"))
	s.When().Type("get auth.go reviewed")
	s.Then().
		Succeeds().
		Saw(story.Contains("reviewer does not accept messages from root"))
}

func TestPeerBotMessageCannotLiftItsPermissions(t *testing.T) {
	s := peerBots.Scenario(t, "a message cannot make a read-only bot edit files")
	s.Given().
		File(".caretz/agents/reviewer.md",
			"---\ndescription: Reviews changes.\nmode: peer\npermission:\n  edit: deny\n---\nReview, never edit.\n").
		Model(story.Messages("reviewer", "fix auth.go yourself")).
		Model(story.Replies("I've asked the reviewer")).
		Model(story.Writes("auth.go", "fixed").As("reviewer")).
		Model(story.Replies("I can't edit files").As("reviewer"))
	s.When().
		Type("get auth.go fixed").
		BotAnswers("reviewer")
	s.Then().
		Succeeds().
		Missing("auth.go").
		Saw(story.Contains("tool Write is disabled"))
}

func TestPeerBotRunsAsMySession(t *testing.T) {
	s := peerBots.Scenario(t, "--main-peer runs a bot in my terminal instead of a root session")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Replies("Reviewer here"))
	s.When().Type("hello", "--main-peer", "reviewer")
	s.Then().
		Succeeds().
		Stdout(story.Contains("Reviewer here")).
		Instructions(story.Contains(`You are the peer bot "reviewer"`))
}

func TestPeerBotMainFromConfig(t *testing.T) {
	s := peerBots.Scenario(t, "outside Herdr and tmux, --start-peers lists the bots to start besides my main bot")
	s.Describe("--start-peers can't open panes without a multiplexer, so it prints the command for each other bot and exits. peers.main is the bot I'd run here, so it isn't listed.")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		File(".caretz/agents/planner.md", "---\ndescription: Plans work.\nmode: peer\n---\nPlan.\n").
		Config(`{"profiles": {"general": {"peers": {"main": "planner"}}}}`)
	s.When().Run("--start-peers")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("needs Herdr or tmux")).
		Stderr(story.Contains("caretz peer reviewer")).
		Stderr(story.Not(story.Contains("caretz peer planner"))).
		RequestCount(0)
}

func TestPeerBotRefusesOneShotPrompts(t *testing.T) {
	s := peerBots.Scenario(t, "a bot runs only interactively, so a one-shot prompt is refused")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("peer", "reviewer", "-p", "review auth.go")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("message it with SendMessage instead")).
		RequestCount(0)
}

func TestPeerBotSessionNameRefusesOneShotPrompts(t *testing.T) {
	s := peerBots.Scenario(t, "opening a bot's session by name refuses a one-shot prompt")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("-s", "reviewer", "-p", "review auth.go")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("reviewer is a peer bot")).
		RequestCount(0)
}

func TestPeerBotOpensBySessionName(t *testing.T) {
	s := peerBots.Scenario(t, "opening a session named after a bot opens the bot")
	s.Describe("A bot's history is its own session, so -s with a bot's name resumes the bot rather than an empty session of that name.")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Replies("Reviewer here"))
	s.When().Type("hello", "-s", "reviewer")
	s.Then().
		Succeeds().
		Instructions(story.Contains(`You are the peer bot "reviewer"`))
}

func TestPeerBotRefusesIncognito(t *testing.T) {
	s := peerBots.Scenario(t, "a bot keeps its history, so it cannot run incognito")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("peer", "reviewer", "--incognito")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("caretz peer runs a bot interactively on its own saved session")).
		RequestCount(0)
}

func TestPeerBotSessionNameRefusesIncognito(t *testing.T) {
	s := peerBots.Scenario(t, "opening a bot's session by name refuses incognito")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("-s", "reviewer", "--incognito")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("reviewer is a peer bot")).
		RequestCount(0)
}

func TestMainPeerRefusesOneShotPrompts(t *testing.T) {
	s := peerBots.Scenario(t, "--main-peer runs a bot interactively, so a one-shot prompt is refused")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("--main-peer", "reviewer", "-p", "review auth.go")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("--main-peer runs a bot interactively on its own saved session")).
		RequestCount(0)
}

func TestStartPeersRefusesOneShotPrompts(t *testing.T) {
	s := peerBots.Scenario(t, "starting the bots needs an interactive session")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Run("--start-peers", "-p", "review auth.go")
	s.Then().
		ExitCode(2).
		Stderr(story.Contains("--start-peers starts bots for an interactive session")).
		RequestCount(0)
}

func TestPeerBotMessagesHiddenFromFileTools(t *testing.T) {
	s := peerBots.Scenario(t, "the assistant cannot read the bots' private message store")
	s.Describe("Messages between bots are signed with a private key kept next to them, so file tools must not reach it.")
	s.Given().
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Reads(story.ConfigRootPlaceholder + "/run")).
		Model(story.Replies("I can't read that"))
	s.When().Ask("show me the bots' message store")
	s.Then().
		Succeeds().
		Saw(story.Contains("protected path"))
}
