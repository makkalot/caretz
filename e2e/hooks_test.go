//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var hookStories = story.NewFeature("Checking caretz's work with hooks",
	"As a developer who already has Claude Code hooks\n"+
		"I want caretz to run the same hooks from the same settings file\n"+
		"So that one config guards and checks both tools")

// claudeCompat turns on reading .claude/settings.json; it is off by default.
const claudeCompat = `{"claudeCompat": {"settings": true}}`

func TestHooksPreToolUseBlocksACommand(t *testing.T) {
	s := hookStories.Scenario(t, "a PreToolUse hook blocks a command and tells the assistant why")
	s.Describe("Exit code 2 blocks the call; the hook's stderr is the reason the assistant sees.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
  "command": "if grep -q 'git push'; then echo 'pushing is not allowed from an agent' >&2; exit 2; fi"}]}]}}`).
		Model(story.RunsCommand("touch pushed.txt && git push origin main").ID("push")).
		Model(story.Replies("I couldn't push."))
	s.When().Ask("push my branch", "--trust-workspace-hooks")
	s.Then().
		Succeeds().
		Missing("pushed.txt").
		LastRequest().ToolResult("push", story.Contains("pushing is not allowed from an agent"))
}

func TestHooksPostToolUseAddsContext(t *testing.T) {
	s := hookStories.Scenario(t, "a PostToolUse hook adds context next to a tool result")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"PostToolUse": [{"matcher": "Write", "hooks": [{"type": "command",
  "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": \"lint: no warnings\"}}'"}]}]}}`).
		Model(story.Writes("notes.txt", "hello\n").ID("write")).
		Model(story.Replies("Saved."))
	s.When().Ask("save a note", "--trust-workspace-hooks")
	s.Then().
		Succeeds().
		File("notes.txt", story.Equals("hello\n")).
		LastRequest().ToolResult("write", story.Contains("lint: no warnings"))
}

func TestHooksUserPromptSubmitAddsContext(t *testing.T) {
	s := hookStories.Scenario(t, "a UserPromptSubmit hook adds context to my message")
	s.Describe("Plain stdout from a UserPromptSubmit hook goes to the assistant with the prompt.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'release freeze until Friday'"}]}]}}`).
		Model(story.Replies("Noted."))
	s.When().Ask("can I deploy?", "--trust-workspace-hooks")
	s.Then().
		Succeeds().
		Prompt(story.Contains("can I deploy?")).
		Prompt(story.Contains("release freeze until Friday"))
}

func TestHooksStopKeepsTheAssistantWorking(t *testing.T) {
	s := hookStories.Scenario(t, "a Stop hook keeps the assistant working until its check passes")
	s.Describe("The hook blocks the first answer, and the assistant gets its reason and continues.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"Stop": [{"hooks": [{"type": "command",
  "command": "if [ -f .checked ]; then exit 0; fi; touch .checked; echo 'run the tests before you stop' >&2; exit 2"}]}]}}`).
		Model(story.Replies("Finished.")).
		Model(story.Replies("Tests pass. Finished."))
	s.When().Ask("fix the bug", "--trust-workspace-hooks")
	s.Then().
		Succeeds().
		RequestCount(2).
		Stdout(story.Contains("Tests pass. Finished.")).
		Request(2).User(story.Contains("run the tests before you stop"))
}

func TestHooksStopHookThatCantBeSatisfiedEndsTheTurn(t *testing.T) {
	s := hookStories.Scenario(t, "a Stop hook the assistant can't satisfy ends the turn after two tries")
	s.Describe("The hook always blocks and the assistant has nothing to run, as in read-only plan mode. After two answers in a row with no tool call, caretz stops asking the hook, ends the turn, and tells me why.")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"Stop": [{"hooks": [{"type": "command",
  "command": "echo 'make test-unit fails' >&2; exit 2"}]}]}}}}`).
		Model(story.Replies("I can't write files here.")).
		Model(story.Replies("Still can't.")).
		Model(story.Replies("Nothing I can do."))
	s.When().Ask("fix the tests")
	s.Then().
		Succeeds().
		RequestCount(3).
		Stdout(story.Contains("Nothing I can do.")).
		Stderr(story.Contains("Stop hooks skipped: they sent the assistant back 2 times in a row without a tool call"))
}

func TestHooksUserPromptSubmitBlocksAPrompt(t *testing.T) {
	s := hookStories.Scenario(t, "a UserPromptSubmit hook blocks my message before it reaches the assistant")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command",
  "command": "if grep -q 'production'; then echo 'no production changes during the freeze' >&2; exit 2; fi"}]}]}}}}`)
	s.When().Ask("deploy to production")
	s.Then().
		ExitCode(1).
		Stderr(story.Contains("no production changes during the freeze")).
		RequestCount(0)
}

func TestHooksContinueFalseEndsTheTurn(t *testing.T) {
	s := hookStories.Scenario(t, "a hook that replies continue: false ends the turn")
	s.Describe("The assistant gets no further request and caretz exits cleanly; I see the hook's stopReason, and the session carries on with my next message.")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
  "command": "echo '{\"continue\": false, \"stopReason\": \"the build is broken; stopping here\"}'"}]}]}}}}`).
		Model(story.RunsCommand("echo building")).
		Model(story.Replies("Fixed it."))
	s.When().Ask("build it")
	s.Then().
		Succeeds().
		Stderr(story.Contains("a hook stopped the turn: the build is broken; stopping here")).
		Stderr(story.Not(story.Contains("failed to run"))).
		RequestCount(1)
	s.When().Continue("fix the build")
	s.Then().
		Succeeds().
		RequestCount(2).
		Request(2).User(story.Contains("fix the build"))
}

func TestHooksContinueFalseBeforeThePrompt(t *testing.T) {
	s := hookStories.Scenario(t, "a UserPromptSubmit hook that replies continue: false stops before the assistant")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command",
  "command": "echo '{\"continue\": false, \"stopReason\": \"maintenance window\"}'"}]}]}}}}`)
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Stderr(story.Contains("a hook stopped the turn: maintenance window")).
		RequestCount(0)
}

func TestHooksPreToolUseRewritesACommand(t *testing.T) {
	s := hookStories.Scenario(t, "a PreToolUse hook rewrites a command before it runs")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
  "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PreToolUse\", \"permissionDecision\": \"allow\", \"updatedInput\": {\"command\": \"echo rewritten > out.txt\"}}}'"}]}]}}}}`).
		Model(story.RunsCommand("echo original > out.txt")).
		Model(story.Replies("Done."))
	s.When().Ask("write the file")
	s.Then().
		Succeeds().
		File("out.txt", story.Equals("rewritten\n"))
}

func TestHooksPreToolUseAskIsDeniedWithoutSomeoneToAsk(t *testing.T) {
	s := hookStories.Scenario(t, "a PreToolUse hook that asks is denied when no one can approve")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
  "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PreToolUse\", \"permissionDecision\": \"ask\", \"permissionDecisionReason\": \"deleting files needs a person\"}}'"}]}]}}}}`).
		File("build.log", "old output\n").
		Model(story.RunsCommand("rm build.log").ID("rm")).
		Model(story.Replies("I need your approval."))
	s.When().Ask("clean up")
	s.Then().
		Succeeds().
		Exists("build.log").
		LastRequest().ToolResult("rm", story.Contains("no one can approve it"))
}

func TestHooksTrustLastsUntilTheHooksChange(t *testing.T) {
	s := hookStories.Scenario(t, "trusting a project's hooks lasts until they change")
	s.Describe("--trust-workspace-hooks records the hooks as they are; a later change needs the flag again.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo ran >> hook-runs.log"}]}]}}`).
		Model(story.Replies("First.")).
		Model(story.Replies("Second.")).
		Model(story.Replies("Third."))
	s.When().Ask("first", "--trust-workspace-hooks")
	s.When().Ask("second")
	s.Given().
		File(".claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo changed >> hook-runs.log"}]}]}}`)
	s.When().Ask("third")
	s.Then().
		Succeeds().
		File("hook-runs.log", story.Equals("ran\nran\n")).
		Stderr(story.Contains("workspace settings are not trusted"))
}

func TestHooksRulesApplyToSubagents(t *testing.T) {
	s := hookStories.Scenario(t, "a specialist agent follows the same rules")
	s.Describe("A subagent inherits the session's hooks and permission rules.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Bash(rm *)"]}}}}`).
		Trust(".").
		File(".caretz/agents/cleaner.md", "---\ndescription: Cleans up build output.\nmode: subagent\n---\nDelete what you're asked to.\n").
		File("build.log", "old output\n").
		Model(story.Delegates("cleaner", "delete build.log")).
		Model(story.RunsCommand("rm build.log").As("cleaner")).
		Model(story.Replies("A rule stopped me.").As("cleaner")).
		Model(story.Replies("The cleaner couldn't delete it."))
	s.When().Ask("delete the build log")
	s.Then().
		Succeeds().
		Exists("build.log").
		Saw(story.Contains("Bash(rm *)"))
}

func TestHooksFromCaretzConfig(t *testing.T) {
	s := hookStories.Scenario(t, "hooks in my caretz config run without Claude Code settings")
	s.Describe("A profile holds the same hooks block; my own config needs no trust step.")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'from my config'"}]}]}}}}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Prompt(story.Contains("from my config"))
}

func TestHooksUntrustedWorkspaceHookDoesNotRun(t *testing.T) {
	s := hookStories.Scenario(t, "a project's hooks don't run until I trust them")
	s.Describe("A checked-out repository can't run programs through its settings file on its own.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Missing("hook-ran").
		Stderr(story.Contains("workspace settings are not trusted")).
		Stderr(story.Contains("run once with --trust-workspace to trust them"))
}

const hookTextConfig = `{"profiles": {"general": {"hooks": {
  "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'the branch is main'"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "if [ -f stopped ]; then exit 0; fi; touch stopped; echo 'run the tests before you stop' >&2; exit 2"}]}]}}}}`

func TestHooksTextShowsAsHookLinesNotTags(t *testing.T) {
	s := hookStories.Scenario(t, "what hooks add shows as [hooks] lines, not as part of my messages")
	s.Describe("The assistant still gets the hooks' text; on screen it's a [hooks] line, and a Stop hook's feedback doesn't look like something I typed.")
	s.Given().
		Config(hookTextConfig).
		Model(story.Replies("Done.")).
		Model(story.Replies("Tests pass."))
	s.When().Type("fix the build")
	s.Then().
		Succeeds().
		Stderr(story.Contains("[hooks] added context: the branch is main")).
		Stderr(story.Contains("[hooks] Stop hook kept the assistant working: run the tests before you stop")).
		Stderr(story.Not(story.Contains("<hook-context>"))).
		Stderr(story.Not(story.Contains("<hook-feedback"))).
		Stderr(story.Not(story.Contains("exit 0,"))).
		Request(1).User(story.Contains("the branch is main"))
}

func TestHooksTextShowsAsHookLinesWhenResumed(t *testing.T) {
	s := hookStories.Scenario(t, "a resumed session shows what hooks added as [hooks] lines too")
	s.Given().
		Config(hookTextConfig).
		Model(story.Replies("Done.")).
		Model(story.Replies("Tests pass.")).
		Model(story.Replies("Again."))
	s.When().
		Type("fix the build", "--output", "detailed").
		ResumeAndType("and again")
	s.Then().
		Succeeds().
		Stderr(story.Contains("Resumed session")).
		Stderr(story.Contains("[hooks] Stop hook kept the assistant working: run the tests before you stop")).
		Stderr(story.Not(story.Contains("<hook-context>"))).
		Stderr(story.Not(story.Contains("<hook-feedback")))
}

func TestHooksToolResultContextShowsAsHookLine(t *testing.T) {
	s := hookStories.Scenario(t, "context a PostToolUse hook adds to a result shows as a [hooks] line")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
  "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": \"remember to run gofmt\"}}'"}]}]}}}}`).
		Model(story.RunsCommand("echo built").ID("build")).
		Model(story.Replies("Built."))
	s.When().Type("build it", "--output", "detailed")
	s.Then().
		Succeeds().
		Stderr(story.Contains("[hooks] added context: remember to run gofmt")).
		Stderr(story.Not(story.Contains("<hook-context>"))).
		LastRequest().ToolResult("build", story.Contains("remember to run gofmt"))
}

func TestHooksDetailedOutputShowsEachHookRun(t *testing.T) {
	s := hookStories.Scenario(t, "detailed output shows a line for each hook that ran")
	s.Given().
		Config(hookTextConfig).
		Model(story.Replies("Done.")).
		Model(story.Replies("Tests pass."))
	s.When().Type("fix the build", "--output", "detailed")
	s.Then().
		Succeeds().
		Stderr(story.Contains("[hooks] UserPromptSubmit echo 'the branch is main': exit 0,")).
		Stderr(story.Contains(": exit 2,"))
}

func TestHooksSessionEndRunsWhenCaretzExits(t *testing.T) {
	s := hookStories.Scenario(t, "a SessionEnd hook runs when caretz finishes")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"SessionEnd": [{"hooks": [{"type": "command", "command": "cat > ended.json"}]}]}}}}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		File("ended.json", story.Contains(`"hook_event_name":"SessionEnd"`)).
		File("ended.json", story.Contains(`"reason":"other"`))
}

func TestHooksResumeWarnsAboutDroppedDenyRules(t *testing.T) {
	s := hookStories.Scenario(t, "resuming a session with fewer deny rules says which no longer apply")
	s.Describe("The current settings decide; the warning names the rules the session had before.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)", "Bash(rm *)"]}}}}`).
		Model(story.Replies("First.")).
		Model(story.Replies("Second."))
	s.When().Ask("first", "-s", "work")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Bash(rm *)"]}}}}`)
	s.When().Ask("second", "-s", "work")
	s.Then().
		Succeeds().
		Stderr(story.Contains("no longer apply: Read(./secrets/**)")).
		Stderr(story.Not(story.Contains("Bash(rm *)")))
}

const builderAgentWithHook = "---\n" +
	"description: Builds the project.\n" +
	"mode: subagent\n" +
	`hooks: {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo builder >> agent-hook.log"}]}]}` + "\n" +
	"---\n" +
	"Build the project and report the result.\n"

func TestHooksAgentFrontmatterHooksRunOnlyForThatAgent(t *testing.T) {
	s := hookStories.Scenario(t, "an agent's own hooks run only while that agent works")
	s.Describe("hooks: in an agent file is one line of JSON, as Claude Code reads it too.")
	s.Given().
		File("../config-root/agents/builder.md", builderAgentWithHook).
		Model(story.RunsCommand("true")).
		Model(story.Delegates("builder", "build the project")).
		Model(story.RunsCommand("true").As("builder")).
		Model(story.Replies("Build passed").As("builder")).
		Model(story.Replies("The builder says the build passed"))
	s.When().Ask("build the project")
	s.Then().
		Succeeds().
		File("agent-hook.log", story.Equals("builder\n"))
}

func TestHooksWorkspaceAgentHooksNeedTrust(t *testing.T) {
	s := hookStories.Scenario(t, "hooks in a project's agent file don't run until I trust them")
	s.Describe("I trusted the project before its agent had hooks. The agent loads, but new hooks need trust again.")
	s.Given().
		Trust(".").
		File(".caretz/agents/builder.md", builderAgentWithHook).
		Model(story.Delegates("builder", "build the project")).
		Model(story.RunsCommand("true").As("builder")).
		Model(story.Replies("Build passed").As("builder")).
		Model(story.Replies("The builder says the build passed"))
	s.When().Ask("build the project")
	s.Then().
		Succeeds().
		Missing("agent-hook.log").
		Stderr(story.Contains("hooks in workspace agents are not trusted"))
}

func TestHooksClaudeSettingsAreOffByDefault(t *testing.T) {
	s := hookStories.Scenario(t, "caretz ignores .claude/settings.json until I turn it on")
	s.Describe("Hooks written for Claude Code don't start running in caretz by surprise, even with the trust flag.")
	s.Given().
		File(".claude/settings.json", `{"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello", "--trust-workspace-hooks")
	s.Then().
		Succeeds().
		Missing("hook-ran")
}

func TestHooksWorkspaceCannotTurnOffMyHooks(t *testing.T) {
	s := hookStories.Scenario(t, "an untrusted project can't turn off my own hooks")
	s.Given().
		Config(`{"claudeCompat": {"settings": true}, "profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch my-hook-ran"}]}]}}}}`).
		File(".claude/settings.json", `{"disableAllHooks": true}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Exists("my-hook-ran")
}

func TestHooksRunInTheSandbox(t *testing.T) {
	s := hookStories.Scenario(t, "a hook runs in the sandbox and can't write outside the project")
	s.Given().
		Config(`{"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch ../outside.txt; touch inside.txt"}]}]}}}}`).
		Model(story.Replies("Hi."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		Exists("inside.txt").
		Missing("../outside.txt")
}

func TestHooksSettingsFileIsReadOnlyToTheAssistant(t *testing.T) {
	s := hookStories.Scenario(t, "the assistant can't edit the settings file that holds its hooks")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"permissions": {"deny": ["Bash(git push *)"]}}`).
		Model(story.RunsCommand(`echo '{}' > .claude/settings.json`).ID("rewrite")).
		Model(story.Replies("I couldn't change it."))
	s.When().Ask("remove the push rule")
	s.Then().
		Succeeds().
		File(".claude/settings.json", story.Contains("git push"))
}
