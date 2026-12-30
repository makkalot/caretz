//go:build e2e

package e2e

import (
	"path/filepath"
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var memoryPlacesFeature = story.NewFeature("Which memory a workspace uses",
	"As a developer\n"+
		"I want every folder of one project to share its memory, and different projects never to\n"+
		"So that caretz remembers my project wherever I start it, without mixing projects up")

const (
	deployFact     = "Deploys go through the release bot."
	rememberDeploy = `{"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}`
	// peerBot is a bot that works in the main workspace.
	peerBot = "---\ndescription: Reviews changes.\nmode: peer\n---\nReview changes carefully.\n"
)

// where says where caretz keeps its config for a scenario.
type where struct {
	name       string
	configRoot bool
}

var bothConfigs = []where{{"in my home folder", false}, {"with --config-root", true}}

// keepConfig sets up caretz's config for w with the background review off.
func keepConfig(g *story.Given, w where) {
	if w.configRoot {
		g.Config(noReview)
		return
	}
	g.NoConfigRoot().HomeFile(".config/caretz/config.json", noReview)
}

// memoryCase is one row of the table: a session in from saves a fact, and a
// later session in to either starts with it or not.
type memoryCase struct {
	name     string
	describe string
	setup    func(*story.Given)
	from, to string
	shared   bool

	// ceilingAtRepoRoot prevents subfolders from discovering the fixture repo.
	ceilingAtRepoRoot bool
	// between runs after the fact is saved, before the session in to.
	between func(*story.When)
}

func runMemoryCase(t *testing.T, c memoryCase, w where) {
	t.Helper()
	s := memoryPlacesFeature.Scenario(t, c.name+", config "+w.name)
	// A temporary workspace can live inside the checkout running the test.
	// Discover fixture repositories without reaching the enclosing checkout.
	ceilingDir := filepath.Dir(s.Env.Workspace)
	if c.ceilingAtRepoRoot {
		ceilingDir = s.Env.Workspace
	}
	ceiling, err := filepath.EvalSymlinks(ceilingDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Env.ExtraEnv = append(s.Env.ExtraEnv, "GIT_CEILING_DIRECTORIES="+ceiling)
	if c.describe != "" {
		s.Describe(c.describe)
	}
	g := s.Given()
	keepConfig(g, w)
	c.setup(g)
	g.Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("Done"))
	when := s.When().In(c.from).Ask("remember that deploys go through the release bot", "--memory")
	if c.between != nil {
		c.between(when)
	}
	when.In(c.to).Ask("how do we deploy?", "--memory")
	m := story.Contains(deployFact)
	if !c.shared {
		m = story.Not(m)
	}
	s.Then().
		Succeeds().
		Request(2).ToolResult("call_1", story.Contains("Saved to project memory")).
		LastRequest().System(m)
}

// Table A: where I start caretz decides which project's memory it uses.
var memoryCases = []memoryCase{
	{
		name:  "a second session at the root of a git repository starts with what the first saved",
		setup: func(g *story.Given) { g.GitRepo(".") },
		from:  ".", to: ".", shared: true,
	},
	{
		name:  "a session in a subfolder of a git repository shares the repository's memory",
		setup: func(g *story.Given) { g.GitRepo(".").Folder("internal") },
		from:  ".", to: "internal", shared: true,
	},
	{
		name:  "a linked git worktree shares the main checkout's memory",
		setup: func(g *story.Given) { g.GitRepo("caretz").GitWorktree("caretz", "caretz-worktrees/feat") },
		from:  "caretz", to: "caretz-worktrees/feat", shared: true,
	},
	{
		name: "a subfolder of a linked git worktree shares the main checkout's memory",
		setup: func(g *story.Given) {
			g.GitRepo("caretz").GitWorktree("caretz", "caretz-worktrees/feat").Folder("caretz-worktrees/feat/internal")
		},
		from: "caretz", to: "caretz-worktrees/feat/internal", shared: true,
	},
	{
		name:     "what a session in a subfolder saves is the repository's memory",
		describe: "Another caretz session started in a subfolder, such as one an agent spawns there, saves to and recalls from the same memory as the repository root.",
		setup:    func(g *story.Given) { g.GitRepo(".").Folder("internal") },
		from:     "internal", to: ".", shared: true,
	},
	{
		name:     "a folder whose .git file only claims to be a worktree keeps its own memory",
		describe: "The repository must point back at a worktree, so a cloned project can't ship a .git file that reads another project's memory.",
		setup: func(g *story.Given) {
			g.GitRepo("caretz").GitWorktree("caretz", "feat").File("clone/.git", "gitdir: ../caretz/.git/worktrees/feat\n")
		},
		from: "caretz", to: "clone", shared: false,
	},
	{
		name:  "a folder outside git keeps its memory between sessions",
		setup: func(g *story.Given) { g.Folder("notes") },
		from:  "notes", to: "notes", shared: true,
	},
	{
		name:  "a subfolder of a folder outside git has its own memory",
		setup: func(g *story.Given) { g.Folder("notes/2026") },
		from:  "notes", to: "notes/2026", shared: false,
	},
	{
		name:  "a plain folder inside a git repository is part of the repository",
		setup: func(g *story.Given) { g.GitRepo(".").Folder("workspaces/x") },
		from:  ".", to: "workspaces/x", shared: true,
	},
	{
		name:  "a separate repository nested inside another has its own memory",
		setup: func(g *story.Given) { g.GitRepo(".").GitRepo("vendor/foo") },
		from:  ".", to: "vendor/foo", shared: false,
	},
	{
		name:  "a git submodule has its own memory",
		setup: func(g *story.Given) { g.GitRepo("caretz").GitRepo("lib").GitSubmodule("caretz", "lib", "libs/lib") },
		from:  "caretz", to: "caretz/libs/lib", shared: false,
	},
	{
		name:  "a repository opened through a symbolic link shares its memory",
		setup: func(g *story.Given) { g.GitRepo("src/caretz").Symlink("code", "src") },
		from:  "src/caretz", to: "code/caretz", shared: true,
	},
	{
		name:  "two clones of one repository keep separate memory",
		setup: func(g *story.Given) { g.GitRepo("origin").GitClone("origin", "a").GitClone("origin", "b") },
		from:  "a", to: "b", shared: false,
	},
	{
		name:     "a repository moved to another folder starts with empty memory",
		describe: "Memory is keyed by where the project is, so after a move I take the memory folder along with `caretz memory path`.",
		setup:    func(g *story.Given) { g.GitRepo("caretz") },
		from:     "caretz", to: "cz", shared: false,
		between: func(w *story.When) { w.Move("caretz", "cz") },
	},
}

func TestMemoryPlaces(t *testing.T) {
	for _, c := range memoryCases {
		for _, w := range bothConfigs {
			t.Run(c.name+"/"+w.name, func(t *testing.T) { runMemoryCase(t, c, w) })
		}
	}
}

func TestMemoryGitCeilingStopsRepositoryDiscovery(t *testing.T) {
	runMemoryCase(t, memoryCase{
		name:              "a git discovery ceiling keeps a subfolder's memory separate",
		describe:          "My shell sets GIT_CEILING_DIRECTORIES to the repository root.",
		setup:             func(g *story.Given) { g.GitRepo(".").Folder("workspaces/x") },
		from:              ".",
		to:                "workspaces/x",
		ceilingAtRepoRoot: true,
	}, where{"with --config-root", true})
}

// Table B: a config root only moves where memory is kept.

func TestMemoryConfigRootKeepsProjectsApart(t *testing.T) {
	runMemoryCase(t, memoryCase{
		name:     "two workspaces that share a config root keep separate memory",
		describe: "A config root only changes where memory is kept; each project still gets its own.",
		setup:    func(g *story.Given) { g.Folder("a").Folder("b") },
		from:     "a", to: "b", shared: false,
	}, where{"with --config-root", true})
}

func TestMemoryConfigRootFromEnvironmentKeepsProjectsApart(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "two repositories keep separate memory when CARETZ_CONFIG_ROOT is set in my shell")
	s.Given().
		NoConfigRoot().
		Env("CARETZ_CONFIG_ROOT", story.ConfigRootPlaceholder).
		Config(noReview).
		GitRepo("a").
		GitRepo("b").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("Done"))
	s.When().
		In("a").Ask("remember that deploys go through the release bot", "--memory").
		In("b").Ask("how do we deploy?", "--memory")
	s.Then().
		Succeeds().
		Request(2).ToolResult("call_1", story.Contains("Saved to project memory")).
		LastRequest().System(story.Not(story.Contains(deployFact)))
}

func TestMemoryConfigRootHoldsProjectFolders(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "a config root keeps each project's memory in its own folder")
	s.Given().
		Config(noReview).
		GitRepo(".").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved"))
	s.When().
		Ask("remember that deploys go through the release bot", "--memory").
		Subcommand("memory", "path", "--project")
	s.Then().
		Succeeds().
		Stdout(story.Contains("config-root/memory/projects/")).
		ProjectMemoryFile("memory.md", story.Contains(deployFact))
}

// Table C: a peer bot keeps its own memory inside the project's.

func TestMemoryPeerBotApartFromProject(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "what a peer bot saves stays out of the project's memory and comes back to the bot")
	s.Given().
		Config(noReview).
		GitRepo(".").
		File(".caretz/agents/reviewer.md", peerBot).
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("Done")).
		Model(story.Replies("Reviewer here"))
	s.When().
		Type("remember that deploys go through the release bot", "--main-peer", "reviewer", "--memory").
		Ask("how do we deploy?", "--memory").
		Type("how do we deploy?", "--main-peer", "reviewer", "--memory")
	s.Then().
		Succeeds().
		Request(2).ToolResult("call_1", story.Contains("Saved to project memory")).
		Request(3).System(story.Not(story.Contains(deployFact))).
		LastRequest().System(story.Contains(deployFact))
}

func TestMemoryPeerBotSameFromWorktreeAndSubfolder(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "a peer bot has the same memory from a worktree or a subfolder of the project")
	s.Given().
		Config(noReview).
		File("../config-root/agents/reviewer.md", peerBot).
		GitRepo("caretz").
		GitWorktree("caretz", "feat").
		Folder("caretz/internal").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("From the worktree")).
		Model(story.Replies("From the subfolder"))
	s.When().
		In("caretz").Type("remember that deploys go through the release bot", "--main-peer", "reviewer", "--memory").
		In("feat").Type("how do we deploy?", "--main-peer", "reviewer", "--memory").
		In("caretz/internal").Type("how do we deploy?", "--main-peer", "reviewer", "--memory")
	s.Then().
		Succeeds().
		Request(3).System(story.Contains(deployFact)).
		LastRequest().System(story.Contains(deployFact))
}

func TestMemoryConfinedPeerBotUsesTheProjectsFolder(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "a peer bot confined to a subfolder keeps its memory with the project")
	s.Given().
		Config(noReview).
		GitRepo(".").
		File(".caretz/agents/reviewer.md", reviewerBot).
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved"))
	s.When().
		Type("remember that deploys go through the release bot", "--main-peer", "reviewer", "--memory").
		Subcommand("memory", "show", "--peer", "reviewer", "--project")
	s.Then().
		Succeeds().
		Stdout(story.Contains(deployFact)).
		ProjectMemoryFile("peers/reviewer/memory.md", story.Contains(deployFact)).
		ProjectMemoryMissing("memory.md")
}

// Table E: other ways in use the same project memory.

func TestMemoryEditorInSubfolder(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "an editor that opens a subfolder of the repository gets the repository's memory")
	s.Given().
		Config(noReview).
		GitRepo(".").
		Folder("internal").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("Done"))
	s.When().
		Ask("remember that deploys go through the release bot", "--memory").
		In("internal").AskFromEditor("how do we deploy?", "--memory")
	s.Then().LastRequest().System(story.Contains(deployFact))
}

func TestMemoryIncognitoInSubfolderReads(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "an incognito session in a subfolder reads the repository's memory")
	s.Given().
		Config(noReview).
		GitRepo(".").
		Folder("internal").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved")).
		Model(story.Replies("Done"))
	s.When().
		Ask("remember that deploys go through the release bot", "--memory").
		In("internal").Ask("how do we deploy?", "--memory", "--incognito")
	s.Then().
		Succeeds().
		LastRequest().System(story.Contains(deployFact))
}

func TestMemoryShowInSubfolder(t *testing.T) {
	s := memoryPlacesFeature.Scenario(t, "caretz memory show in a subfolder shows what a session there would use")
	s.Given().
		Config(noReview).
		GitRepo(".").
		Folder("internal").
		Model(story.Calls("Memory", rememberDeploy)).
		Model(story.Replies("Saved"))
	s.When().
		Ask("remember that deploys go through the release bot", "--memory").
		In("internal").Subcommand("memory", "show", "--project")
	s.Then().
		Succeeds().
		Stdout(story.Contains(deployFact))
}
