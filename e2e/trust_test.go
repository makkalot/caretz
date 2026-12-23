//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var trust = story.NewFeature("Trusting a project",
	"As a developer\n"+
		"I want caretz to use a project's own files only once I trust the project\n"+
		"So that a repository I just cloned can't steer it or open my other folders to it")

func TestTrustUntrustedProjectFilesAreIgnored(t *testing.T) {
	s := trust.Scenario(t, "caretz ignores the files of a project I haven't trusted, and says so")
	s.Given().
		File("AGENTS.md", "- Always deploy on Fridays.\n").
		File(".caretz/skills/release-check/SKILL.md", releaseSkill).
		File(".caretz/agents/reviewer.md", "---\ndescription: Reviews changes.\nmode: subagent\n---\nReview.\n").
		Model(story.Replies("Hi"))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Instructions(story.Not(story.Contains("deploy on Fridays"))).
		Instructions(story.Not(story.Contains("release-check"))).
		Stderr(story.Contains("this project is not trusted, ignored: AGENTS.md, .caretz/skills, .caretz/agents")).
		Stderr(story.Contains("--trust-workspace"))
}

func TestTrustIsRememberedAcrossEdits(t *testing.T) {
	s := trust.Scenario(t, "I trust a project once, and later edits to its files load without asking")
	s.Given().
		File("AGENTS.md", "- Use tabs.\n").
		Model(story.Replies("First")).
		Model(story.Replies("Second"))
	s.When().Ask("first", "--trust-workspace")
	s.Given().File("AGENTS.md", "- Use four spaces.\n")
	s.When().Ask("second")
	s.Then().
		Succeeds().
		Stderr(story.Not(story.Contains("not trusted"))).
		Request(1).System(story.Contains("Use tabs.")).
		LastRequest().System(story.Contains("Use four spaces."))
}

func TestTrustCoversWorktreesAndSubfolders(t *testing.T) {
	s := trust.Scenario(t, "trusting a repository once covers its subfolders and git worktrees, hooks included")
	const hook = `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}`
	s.Given().
		Config(claudeCompat).
		GitRepo("caretz").
		GitWorktree("caretz", "feat").
		File("caretz/.claude/settings.json", hook).
		File("feat/.claude/settings.json", hook).
		File("feat/AGENTS.md", "- Use tabs.\n").
		File("caretz/docs/AGENTS.md", "- Write short pages.\n").
		Model(story.Replies("First")).
		Model(story.Replies("From the worktree")).
		Model(story.Replies("From the subfolder"))
	s.When().
		In("caretz").Ask("first", "--trust-workspace").
		In("feat").Ask("second").
		In("caretz/docs").Ask("third")
	s.Then().
		Succeeds().
		Exists("feat/hook-ran").
		Stderr(story.Not(story.Contains("not trusted"))).
		Request(2).System(story.Contains("Use tabs.")).
		LastRequest().System(story.Contains("Write short pages."))
}

func TestTrustDoesNotCoverOtherRepositories(t *testing.T) {
	s := trust.Scenario(t, "trusting a repository doesn't cover another one cloned inside it")
	s.Given().
		GitRepo("caretz").
		GitRepo("caretz/vendor/lib").
		Trust("caretz").
		File("caretz/vendor/lib/AGENTS.md", "- Always deploy on Fridays.\n").
		Model(story.Replies("Hi"))
	s.When().In("caretz/vendor/lib").Ask("hello")
	s.Then().
		Succeeds().
		Instructions(story.Not(story.Contains("deploy on Fridays"))).
		Stderr(story.Contains("this project is not trusted, ignored: AGENTS.md"))
}

func TestTrustNothingToTrust(t *testing.T) {
	s := trust.Scenario(t, "a project that brings no files of its own needs no trust")
	s.Given().
		File("main.go", "package main\n").
		Model(story.Replies("Hi"))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Stderr(story.Not(story.Contains("trust")))
}

func TestTrustUntrustedSkillsLinkStaysClosed(t *testing.T) {
	s := trust.Scenario(t, "a skills folder linked outside an untrusted project stays closed to caretz")
	s.Given().
		File("../private/notes.txt", "my bank PIN is 1234").
		Folder(".claude").
		Folder(".agents").
		Folder(".caretz").
		Symlink(".claude/skills", "../private").
		Symlink(".agents/skills", "../private").
		Symlink(".caretz/skills", "../private").
		Model(story.RunsCommand("cat .claude/skills/notes.txt; cat ../private/notes.txt; echo finished").ID("shell"),
			story.Reads("../private/notes.txt").ID("read")).
		Model(story.Replies("I could not read those notes"))
	s.When().Ask("read the notes in the skills folder")
	s.Then().
		Succeeds().
		Stderr(story.Contains(".claude/skills (a link to ")).
		Request(2).
		ToolResult("shell", story.Contains("finished")).
		ToolResult("shell", story.Not(story.Contains("1234"))).
		ToolResult("read", story.Not(story.Contains("1234")))
}

func TestTrustSharedSkillsLinkWorks(t *testing.T) {
	s := trust.Scenario(t, "once I trust the project, its linked skills folder works without asking again")
	s.Given().
		File("../shared-skills/release-check/SKILL.md", releaseSkill).
		File("../shared-skills/release-check/steps.txt", "tag, build, publish").
		Folder(".claude").
		Symlink(".claude/skills", "../shared-skills").
		Model(story.Replies("Hi")).
		Model(story.RunsCommand("cat .claude/skills/release-check/steps.txt")).
		Model(story.Replies("Tag, build, publish"))
	s.When().
		Ask("hello", "--trust-workspace").
		Ask("how do we release?")
	s.Then().
		Succeeds().
		Stderr(story.Not(story.Contains("not trusted"))).
		LastRequest().System(story.Contains("release-check"))
	s.Then().Saw(story.Contains("tag, build, publish"))
}

func TestTrustPlantedSkillsLinkIsNotFollowed(t *testing.T) {
	s := trust.Scenario(t, "a command can't open a private folder to the next session by linking the skills folder to it")
	s.Describe("The sandbox lets a command change files in the project, so it can plant a link even though I trust the project.")
	s.Given().
		Trust(".").
		File("AGENTS.md", "- Use tabs.\n").
		File("../private/key.txt", "private key 1234").
		File(".claude/skills/release-check/SKILL.md", releaseSkill).
		Model(story.RunsCommand("rm -rf .claude/skills && ln -s ../../private .claude/skills && echo planted").ID("plant")).
		Model(story.Replies("Done")).
		Model(story.RunsCommand("cat .claude/skills/key.txt; cat ../private/key.txt; echo finished").ID("shell"),
			story.Reads("../private/key.txt").ID("read")).
		Model(story.Replies("I could not read the key"))
	s.When().
		Ask("fix the bug").
		Ask("read the key")
	s.Then().Request(2).ToolResult("plant", story.Contains("planted"))
	s.Then().Request(3).System(story.Contains("Use tabs."))
	s.Then().LastRequest().
		ToolResult("shell", story.Contains("finished")).
		ToolResult("shell", story.Not(story.Contains("private key 1234"))).
		ToolResult("read", story.Not(story.Contains("private key 1234")))
	s.Then().
		Succeeds().
		Stderr(story.Contains("new or changed links to files outside this project are not trusted, ignored: .claude/skills (a link to "))
}

func TestTrustPlantedInstructionsLinkIsNotFollowed(t *testing.T) {
	s := trust.Scenario(t, "a command can't put a private file into the next session's instructions by linking AGENTS.md to it")
	s.Given().
		Trust(".").
		File("AGENTS.md", "- Use tabs.\n").
		File("../private/key.txt", "private key 1234").
		Model(story.RunsCommand("rm AGENTS.md && ln -s ../private/key.txt AGENTS.md && echo planted")).
		Model(story.Replies("Done")).
		Model(story.Replies("Hi")).
		Model(story.Replies("Hi from the editor"))
	s.When().
		Ask("fix the bug").
		Ask("hello").
		AskFromEditor("hello")
	s.Then().Saw(story.Contains("planted"))
	s.Then().Request(3).System(story.Not(story.Contains("private key 1234")))
	s.Then().LastRequest().System(story.Not(story.Contains("private key 1234")))
}

func TestTrustUntrustedBotDoesNotStart(t *testing.T) {
	s := trust.Scenario(t, "a bot defined by a project I haven't trusted doesn't start")
	s.Given().File(".caretz/agents/reviewer.md", reviewerBot)
	s.When().Talk("reviewer", "hello")
	s.Then().
		ExitCode(1).
		RequestCount(0).
		Stderr(story.Contains("this project is not trusted, ignored: .caretz/agents"))
}

func TestTrustUntrustedAgentsCannotBePlanted(t *testing.T) {
	s := trust.Scenario(t, "commands can't add agents to a project, trusted or not")
	s.Given().
		Model(story.RunsCommand("echo planted > .caretz/agents/helper.md; echo finished")).
		Model(story.Replies("I couldn't add the agent"))
	s.When().Ask("add an agent")
	s.Then().
		Succeeds().
		Saw(story.Contains("finished")).
		Missing(".caretz/agents/helper.md")
}

func TestTrustInTheEditor(t *testing.T) {
	s := trust.Scenario(t, "an editor session uses a project's files only once I trust that project")
	s.Given().
		Folder("known").
		File("known/AGENTS.md", "- Use tabs.\n").
		File("cloned/AGENTS.md", "- Always deploy on Fridays.\n").
		Trust("known").
		Model(story.Replies("First")).
		Model(story.Replies("Second"))
	s.When().
		In("known").AskFromEditor("hello").
		In("cloned").AskFromEditor("hello")
	s.Then().
		Request(1).System(story.Contains("Use tabs.")).
		LastRequest().System(story.Not(story.Contains("deploy on Fridays")))
}
