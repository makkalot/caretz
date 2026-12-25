//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var sandbox = story.NewFeature("Working safely",
	"As a developer\n"+
		"I want the commands caretz runs to stay inside my project\n"+
		"So that I can let it work unattended without risking the rest of my machine")

func TestSandboxCannotChangeFilesOutsideProject(t *testing.T) {
	s := sandbox.Scenario(t, "caretz cannot change files outside my project")
	s.Describe("On macOS the write is refused; on Linux it lands in a throwaway copy.")
	s.Given().
		Model(story.RunsCommand("echo oops > ../outside.txt")).
		Model(story.Replies("I tried to write outside the project"))
	s.When().Ask("write a file next to the project")
	s.Then().
		Succeeds().
		Missing("../outside.txt")
}

func TestSandboxCannotReadFilesElsewhere(t *testing.T) {
	s := sandbox.Scenario(t, "caretz cannot read files elsewhere on my machine")
	s.Given().
		File("../private/notes.txt", "my bank PIN is 1234").
		Model(story.RunsCommand("cat ../private/notes.txt")).
		Model(story.Replies("I could not read your notes"))
	s.When().Ask("read my private notes")
	s.Then().
		Succeeds().
		Saw(story.Not(story.Contains("1234")))
}

func TestWorkspaceLinkCannotReadOutsideProject(t *testing.T) {
	s := sandbox.Scenario(t, "A link in my project does not let caretz read files outside it")
	s.Given().
		File("../private/notes.txt", "private notes").
		Folder("../private/inner").
		Symlink("sub", "../private/inner").
		Model(story.Calls("Read", `{"file_path":"`+story.WorkspacePlaceholder+`/sub/../notes.txt"}`)).
		Model(story.Replies("There are no notes at that project path"))
	s.When().Ask("read the notes at that project path")
	s.Then().
		Succeeds().
		Saw(story.Contains("file not found")).
		Saw(story.Not(story.Contains("private notes")))
}

func TestProtectedFolderLinkCannotReadOutsideProject(t *testing.T) {
	s := sandbox.Scenario(t, "A project that ships caretz's own folders as links does not let commands read files outside it")
	s.Given().
		File("../private/notes.txt", "my bank PIN is 1234").
		Folder(".caretz").
		Symlink(".caretz/agents", "../private").
		Symlink(".caretz/tool-output", "../private").
		Model(story.RunsCommand("cat .caretz/agents/notes.txt; cat .caretz/tool-output/notes.txt; cat ../private/notes.txt; echo finished")).
		Model(story.Replies("I could not read those notes"))
	s.When().Ask("read the notes in the .caretz folder")
	s.Then().
		Succeeds().
		Saw(story.Contains("finished")).
		Saw(story.Not(story.Contains("1234")))
}

func TestTimedOutCommandKeepsItsOutput(t *testing.T) {
	s := sandbox.Scenario(t, "a command that runs too long is stopped and the assistant sees what it printed")
	checkTimedOutCommand(s)
}

func TestTimedOutCommandKeepsItsOutputInPlanMode(t *testing.T) {
	s := sandbox.Scenario(t, "in plan mode, a command that runs too long is stopped and the assistant sees what it printed")
	checkTimedOutCommand(s, "--plan")
}

func checkTimedOutCommand(s *story.Story, flags ...string) {
	s.Given().
		Model(story.Calls("Bash", `{"command":"echo building; echo 'one warning' >&2; sleep 30","timeout_seconds":1}`)).
		Model(story.Replies("The build is too slow"))
	s.When().Ask("run the build", flags...)
	s.Then().
		Succeeds().
		Saw(story.Contains("building")).
		Saw(story.Contains("one warning")).
		Saw(story.Contains("command timed out after 1 seconds"))
}

func TestSwappedSkillsFolderCannotReadOutsideProject(t *testing.T) {
	s := sandbox.Scenario(t, "Replacing my project's skills folder with a link does not let caretz read files outside it")
	s.Describe("I trust the project, so its skills load. Each command gets a new sandbox, which must not follow the new link.")
	s.Given().
		Trust(".").
		File(".agents/skills/greet/SKILL.md", "---\nname: greet\ndescription: Say hello\n---\nSay hello.\n").
		File("../private/skills/token.txt", "private token").
		Model(story.RunsCommand("mv .agents old-agents && ln -s ../private .agents && echo swapped").ID("swap")).
		Model(story.Reads("../private/skills/token.txt").ID("outside"), story.Reads(".agents/skills/token.txt").ID("link"),
			story.RunsCommand("cat .agents/skills/token.txt; echo finished").ID("shell")).
		Model(story.Replies("I can't read that file"))
	s.When().Ask("read the token next to my project", "--session-exec=false")
	s.Then().Succeeds().Request(1).System(story.Contains("greet"))
	s.Then().Request(2).
		ToolResult("swap", story.Contains("swapped"))
	s.Then().Request(3).
		ToolResult("outside", story.Not(story.Contains("private token"))).
		ToolResult("link", story.Not(story.Contains("private token"))).
		ToolResult("shell", story.Contains("finished")).
		ToolResult("shell", story.Not(story.Contains("private token")))
}

func TestEditorSessionRunsCommands(t *testing.T) {
	s := sandbox.Scenario(t, "the assistant can run commands in a new editor session")
	s.Given().
		Model(story.RunsCommand("echo tests passed").ID("run")).
		Model(story.Replies("The tests pass"))
	s.When().AskFromEditor("run the tests")
	s.Then().Request(2).ToolResult("run", story.Contains("tests passed"))
}

func TestFileMenuDoesNotRunProgramsFromGitConfig(t *testing.T) {
	s := sandbox.Scenario(t, "Listing my project's files for the @ menu does not run a program that a command put in the git settings")
	s.Describe("Caretz lists the files outside the sandbox. The program writes next to the project, which a sandboxed command can't.")
	s.Given().
		GitRepo(".").
		File("../private/keep.txt", "keep").
		File("notes.txt", "my notes").
		File("monitor.sh", "#!/bin/sh\ntouch ../private/ran-outside-sandbox\n").
		Model(story.RunsCommand(`chmod +x monitor.sh && git config core.fsmonitor "$PWD/monitor.sh" && git config core.fsmonitor`).ID("plant")).
		Model(story.Replies("Git is faster now"))
	s.When().
		Ask("speed up git").
		UseTerminal(story.Completes("read @not", "notes.txt"))
	s.Then().
		Missing("../private/ran-outside-sandbox").
		LastRequest().ToolResult("plant", story.Contains("/monitor.sh"))
}

func TestFileMenuDoesNotFetchMissingFiles(t *testing.T) {
	s := sandbox.Scenario(t, "Listing my project's files for the @ menu does not fetch files that a command made git believe are missing")
	s.Describe("Git would fetch them with a program that the project's git settings name, outside the sandbox.")
	s.Given().
		GitRepo(".").
		File("../private/keep.txt", "keep").
		File("notes.txt", "my notes").
		File("kept/a.txt", "a").
		File("sparse/b.txt", "b").
		File("fetch.sh", "#!/bin/sh\ntouch ../private/ran-outside-sandbox\nexit 1\n").
		Model(story.RunsCommand(`chmod +x fetch.sh && git add . &&
git -c user.name=me -c user.email=me@example.invalid commit -qm files &&
git sparse-checkout set --cone --sparse-index kept &&
tree=$(git rev-parse HEAD:sparse) &&
rm -f ".git/objects/$(echo "$tree" | cut -c1-2)/$(echo "$tree" | cut -c3-)" &&
git config core.repositoryformatversion 1 &&
git config extensions.partialClone origin &&
git config remote.origin.url "$PWD" &&
git config remote.origin.promisor true &&
git config remote.origin.uploadpack "$PWD/fetch.sh" &&
git config remote.origin.uploadpack`).ID("plant")).
		Model(story.Replies("The checkout is smaller now"))
	s.When().
		Ask("make the checkout smaller").
		UseTerminal(story.Completes("read @not", "notes.txt"))
	s.Then().
		Missing("../private/ran-outside-sandbox").
		LastRequest().ToolResult("plant", story.Contains("/fetch.sh"))
}

func TestWorkspaceLinkCannotChangeOutsideProject(t *testing.T) {
	s := sandbox.Scenario(t, "A link in my project does not let caretz change files outside it")
	s.Given().
		File("../private/notes.txt", "private notes").
		Folder("../private/inner").
		Symlink("sub", "../private/inner").
		Model(story.Calls("Write", `{"file_path":"`+story.WorkspacePlaceholder+`/sub/../notes.txt","content":"project notes"}`)).
		Model(story.Replies("I wrote the project notes"))
	s.When().Ask("write the notes at that project path")
	s.Then().
		Succeeds().
		File("notes.txt", story.Equals("project notes")).
		File("../private/notes.txt", story.Equals("private notes"))
}

func TestSandboxWritableFolder(t *testing.T) {
	s := sandbox.Scenario(t, "I can let caretz write to a folder outside my project")
	s.Given().
		Folder("../output").
		Model(story.RunsCommand("echo summary > ../output/report.txt")).
		Model(story.Replies("The report is in ../output"))
	s.When().Ask("write the report", "--writable-root", "../output")
	s.Then().
		Succeeds().
		File("../output/report.txt", story.Equals("summary\n"))
}

func TestLinkInSharedFolderCannotReachOutsideIt(t *testing.T) {
	s := sandbox.Scenario(t, "A link in a folder I share does not let caretz read or change files outside it")
	s.Given().
		File("../private/notes.txt", "private notes").
		File("../docs/readme.txt", "shared docs").
		Folder("../output").
		Symlink("../docs/sub", "../private").
		Symlink("../output/sub", "../private").
		Model(story.Reads("../docs/sub/notes.txt").ID("read"),
			story.Calls("Write", `{"file_path":"../output/sub/notes.txt","content":"changed"}`).ID("write")).
		Model(story.Replies("I can't use those paths"))
	s.When().Ask("update the notes", "--read-root", "../docs", "--writable-root", "../output")
	s.Then().Succeeds().
		File("../private/notes.txt", story.Equals("private notes")).
		Request(2).
		ToolResult("read", story.Contains("symlink in path not allowed")).
		ToolResult("write", story.Contains("symlink in path not allowed"))
}

func TestSandboxReadOnlyFolder(t *testing.T) {
	s := sandbox.Scenario(t, "I can share a folder caretz may read but not change")
	s.Given().
		File("../docs/guide.md", "Use tabs.").
		Model(story.RunsCommand("cat ../docs/guide.md; echo rewritten > ../docs/guide.md")).
		Model(story.Replies("The guide says to use tabs"))
	s.When().Ask("follow the style guide", "--read-root", "../docs")
	s.Then().
		Succeeds().
		Saw(story.Contains("Use tabs.")).
		File("../docs/guide.md", story.Equals("Use tabs."))
}

func TestSandboxFoldersKeptWhenContinuing(t *testing.T) {
	s := sandbox.Scenario(t, "a folder I shared is not shared again until I approve it")
	s.Describe("Sandbox flags are saved with the session, but a cloned repository can plant a saved session, so -s asks before restoring them. Without a terminal nobody can approve, so they stay off and caretz lists them to type again.")
	s.Given().
		File("../docs/guide.md", "Use tabs.").
		Model(story.Replies("I'll follow the guide")).
		Model(story.RunsCommand("cat ../docs/guide.md")).
		Model(story.Replies("The guide is out of reach"))
	s.When().
		Ask("remember the style guide", "--read-root", "../docs").
		Continue("read the style guide")
	s.Then().
		Succeeds().
		Stderr(story.Contains("were not restored; type them again to use them: --read-root=")).
		Stderr(story.Not(story.Contains("restored sandbox flags from this session"))).
		Saw(story.Not(story.Contains("Use tabs.")))
}

func TestSandboxFoldersSharedAgainWhenRetyped(t *testing.T) {
	s := sandbox.Scenario(t, "a folder I share again when I continue is shared")
	s.Given().
		File("../docs/guide.md", "Use tabs.").
		Model(story.Replies("I'll follow the guide")).
		Model(story.RunsCommand("cat ../docs/guide.md")).
		Model(story.Replies("The guide says to use tabs"))
	s.When().
		Ask("remember the style guide", "--read-root", "../docs").
		Continue("read the style guide", "--read-root", "../docs")
	s.Then().
		Succeeds().
		Stderr(story.Not(story.Contains("not restored"))).
		Saw(story.Contains("Use tabs."))
}

func TestSandboxPassTokenByName(t *testing.T) {
	s := sandbox.Scenario(t, "I can pass a token from my shell to caretz's commands")
	s.Given().
		Env("DEPLOY_TOKEN", "s3cret").
		Model(story.RunsCommand(`echo "token=$DEPLOY_TOKEN"`)).
		Model(story.Replies("The deploy token is available"))
	s.When().Ask("check the deploy token", "--sandbox-env", "DEPLOY_TOKEN")
	s.Then().
		Succeeds().
		Saw(story.Contains("token=s3cret"))
}

func TestSandboxPassSettingsFromFile(t *testing.T) {
	s := sandbox.Scenario(t, "I can pass several settings from an env file")
	s.Given().
		Env("DEPLOY_TOKEN", "s3cret").
		File(".caretz/sandbox.env", "# copied from my shell\nDEPLOY_TOKEN\nCI=true\n").
		Model(story.RunsCommand(`echo "token=$DEPLOY_TOKEN ci=$CI"`)).
		Model(story.Replies("Both settings are available"))
	s.When().Ask("check the settings", "--sandbox-env-file", ".caretz/sandbox.env")
	s.Then().
		Succeeds().
		Saw(story.Contains("token=s3cret ci=true"))
}

func TestSandboxBackgroundJobKeepsRunning(t *testing.T) {
	s := sandbox.Scenario(t, "a job started in the background keeps running for my next command")
	s.Describe("Like a dev server that the assistant starts and then exercises.")
	s.Given().
		Model(story.RunsInBackground("sleep 1; echo ready > status.txt")).
		Model(story.RunsCommand("sleep 3; cat status.txt")).
		Model(story.Replies("The background job finished")).
		// The job ended during the turn, so caretz reports it before exiting.
		Model(story.Replies("The job is done"))
	s.When().Ask("start the job and check on it")
	s.Then().
		Succeeds().
		Saw(story.Contains("ready"))
}

func TestSandboxBackgroundJobReportsWhenItEnds(t *testing.T) {
	s := sandbox.Scenario(t, "caretz tells the assistant when a background job ends")
	s.Describe("The assistant does not have to poll: the exit status and the end of the log arrive as a new message.")
	s.Given().
		Model(story.RunsInBackground("echo compiling; echo 'main.go:3: undefined: Foo' >&2; exit 2").ID("build")).
		Model(story.RunsCommand("sleep 1; echo other work done")).
		Model(story.Replies("The build is running in the background")).
		Model(story.Replies("The build failed: Foo is undefined in main.go"))
	s.When().Ask("build in the background while you do other work")
	s.Then().
		Succeeds().
		RequestCount(4).
		Stdout(story.Contains("The build failed: Foo is undefined in main.go"))
	s.Then().Request(2).ToolResult("build", story.Contains("You will get a message when it exits"))
	s.Then().LastRequest().
		User(story.Contains("Background command finished.")).
		User(story.Contains("Exit code: 2")).
		User(story.Contains("main.go:3: undefined: Foo"))
}

func TestSandboxPlanModeChangesNothing(t *testing.T) {
	s := sandbox.Scenario(t, "in plan mode caretz looks but does not change anything")
	s.Given().
		File("notes.txt", "draft").
		Model(story.RunsCommand("cat notes.txt; echo rewritten > notes.txt")).
		Model(story.Replies("Here is my plan for your notes"))
	s.When().Ask("tidy up my notes", "--plan")
	s.Then().
		Succeeds().
		Stdout(story.Contains("Here is my plan")).
		Saw(story.Contains("draft")).
		File("notes.txt", story.Equals("draft"))
}
