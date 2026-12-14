//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var permissionRules = story.NewFeature("Setting permission rules",
	"As a developer\n"+
		"I want deny and ask rules, written the way Claude Code reads them\n"+
		"So that the assistant never runs what I've ruled out")

func TestPermissionsDenyRuleBlocksACommand(t *testing.T) {
	s := permissionRules.Scenario(t, "a deny rule blocks a command, even inside a longer command line")
	s.Describe("A project's deny rules apply right away: they can only narrow what runs.")
	s.Given().
		Config(claudeCompat).
		File(".claude/settings.json", `{"permissions": {"deny": ["Bash(git push *)"]}}`).
		Model(story.RunsCommand("touch pushed.txt && git push origin main").ID("push")).
		Model(story.Replies("Pushing is denied here."))
	s.When().Ask("push my branch")
	s.Then().
		Succeeds().
		Missing("pushed.txt").
		LastRequest().ToolResult("push", story.Contains("Bash(git push *)"))
}

func TestPermissionsDenyRuleProtectsAFile(t *testing.T) {
	s := permissionRules.Scenario(t, "a Read deny rule keeps a file away from the assistant")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Read(./.env)"]}}}}`).
		File(".env", "API_TOKEN=very-secret\n").
		Model(story.Reads(".env").ID("read")).
		Model(story.Replies("That file is off limits."))
	s.When().Ask("what's in .env?")
	s.Then().
		Succeeds().
		Saw(story.Not(story.Contains("very-secret"))).
		LastRequest().ToolResult("read", story.Contains("Read(./.env)"))
}

func TestPermissionsReadDenyHidesAFolderFromBash(t *testing.T) {
	s := permissionRules.Scenario(t, "a Read deny rule hides a folder from Bash too")
	s.Describe("The rule becomes a hidden path in the sandbox, so cat can't get around it.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)"]}}}}`).
		File("secrets/api.key", "STRIPE_KEY=very-secret\n").
		Model(story.RunsCommand("cat secrets/api.key; cat SECRETS/api.key; ln -s secrets s && cat s/api.key").ID("cat")).
		Model(story.Replies("I can't read that file."))
	s.When().Ask("what's the stripe key?")
	s.Then().
		Succeeds().
		Saw(story.Not(story.Contains("very-secret"))).
		LastRequest().ToolResult("cat", story.Not(story.Contains("very-secret")))
}

func TestPermissionsReadDenyKeepsAFolderOutOfSearches(t *testing.T) {
	s := permissionRules.Scenario(t, "a search from the project root skips a denied folder")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)"]}}}}`).
		File("secrets/api.key", "STRIPE_KEY=very-secret\n").
		File("main.go", "package main // STRIPE_KEY comes from the environment\n").
		Model(story.Calls("Grep", `{"pattern":"STRIPE_KEY"}`).ID("grep")).
		Model(story.Calls("Find", `{"pattern":"*"}`).ID("find")).
		Model(story.Replies("The key is read from the environment."))
	s.When().Ask("where is STRIPE_KEY used?")
	s.Then().
		Succeeds().
		LastRequest().
		ToolResult("grep", story.Contains("main.go")).
		ToolResult("grep", story.Not(story.Contains("very-secret"))).
		ToolResult("find", story.Contains("main.go")).
		ToolResult("find", story.Not(story.Contains("api.key")))
}

func TestPermissionsEditDenyMakesAFileReadOnlyToBash(t *testing.T) {
	s := permissionRules.Scenario(t, "an Edit deny rule makes a file read-only to Bash too")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["Edit(./go.mod)"]}}}}`).
		File("go.mod", "module example\n").
		Model(story.RunsCommand("echo 'module hacked' > go.mod").ID("write")).
		Model(story.Replies("go.mod is protected."))
	s.When().Ask("rename the module")
	s.Then().
		Succeeds().
		File("go.mod", story.Equals("module example\n"))
}

func TestPermissionsAskRuleIsDeniedWithoutSomeoneToAsk(t *testing.T) {
	s := permissionRules.Scenario(t, "an ask rule denies the call when no one can approve it")
	s.Describe("With -p there is no one to ask, so the rule denies instead of waiting.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"ask": ["Bash(rm *)"]}}}}`).
		File("build.log", "old output\n").
		Model(story.RunsCommand("rm build.log").ID("rm")).
		Model(story.Replies("I need your approval to delete it."))
	s.When().Ask("clean up the log")
	s.Then().
		Succeeds().
		Exists("build.log").
		LastRequest().ToolResult("rm", story.Contains("no one can approve it"))
}

func TestPermissionsDontAskDeniesWithoutAsking(t *testing.T) {
	s := permissionRules.Scenario(t, "defaultMode dontAsk denies what an ask rule would ask about")
	s.Describe("dontAsk only narrows: the call doesn't run, and the assistant is told why rather than that I refused.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"ask": ["Bash(rm *)"], "defaultMode": "dontAsk"}}}}`).
		File("build.log", "old output\n").
		Model(story.RunsCommand("rm build.log").ID("rm")).
		Model(story.Replies("dontAsk is on, so I left the log."))
	s.When().Ask("clean up the log")
	s.Then().
		Succeeds().
		Exists("build.log").
		Stderr(story.Not(story.Contains("dontAsk"))).
		LastRequest().ToolResult("rm", story.Contains("defaultMode dontAsk denies anything that needs approval"))
}

func TestPermissionsBareDenyRemovesATool(t *testing.T) {
	s := permissionRules.Scenario(t, "a bare deny rule takes a tool away")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"deny": ["WebFetch"]}}}}`).
		Model(story.Replies("OK."))
	s.When().Ask("hello")
	s.Then().
		Succeeds().
		CannotUse("WebFetch").
		CanUse("Read")
}

func TestPermissionsDefaultModePlanStartsInPlanMode(t *testing.T) {
	s := permissionRules.Scenario(t, "defaultMode plan starts caretz in plan mode")
	s.Describe("Plan mode only narrows what runs, so a settings file may turn it on.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"defaultMode": "plan"}}}}`).
		File("notes.txt", "draft").
		Model(story.RunsCommand("cat notes.txt; echo rewritten > notes.txt")).
		Model(story.Replies("Here is my plan for your notes"))
	s.When().Ask("tidy up my notes")
	s.Then().
		Succeeds().
		Saw(story.Contains("draft")).
		File("notes.txt", story.Equals("draft"))
}

func TestPermissionsProfilePlanSettingWinsOverDefaultMode(t *testing.T) {
	s := permissionRules.Scenario(t, "a profile's own plan setting wins over defaultMode")
	s.Given().
		Config(`{"profiles": {"general": {"plan": false, "permissions": {"defaultMode": "plan"}}}}`).
		File("notes.txt", "draft").
		Model(story.RunsCommand("echo rewritten > notes.txt")).
		Model(story.Replies("Rewrote your notes"))
	s.When().Ask("tidy up my notes")
	s.Then().
		Succeeds().
		File("notes.txt", story.Equals("rewritten\n"))
}

func TestPermissionsBypassModeIsIgnored(t *testing.T) {
	s := permissionRules.Scenario(t, "settings can't switch the sandbox off")
	s.Describe("defaultMode bypassPermissions is ignored with a warning; the sandbox stays on.")
	s.Given().
		Config(`{"profiles": {"general": {"permissions": {"defaultMode": "bypassPermissions"}}}}`).
		Model(story.RunsCommand("touch ../outside.txt")).
		Model(story.Replies("Done."))
	s.When().Ask("write outside")
	s.Then().
		Succeeds().
		Stderr(story.Contains(`defaultMode "bypassPermissions" ignored`)).
		Missing("../outside.txt")
}
