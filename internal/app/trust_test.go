package app

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/config"
)

func TestProjectResourcesNamesFilesAndLinks(t *testing.T) {
	cwd := t.TempDir()
	if got := projectResources(cwd); len(got) != 0 {
		t.Fatalf("empty project: %v", got)
	}
	// Caretz creates an empty agents directory itself.
	if err := os.MkdirAll(filepath.Join(cwd, ".caretz", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := projectResources(cwd); len(got) != 0 {
		t.Fatalf("empty agents directory: %v", got)
	}
	writeTestFile(t, filepath.Join(cwd, "AGENTS.md"), "rules")
	writeTestFile(t, filepath.Join(cwd, ".caretz", "agents", "reviewer.md"), "agent")
	if err := os.Mkdir(filepath.Join(cwd, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	elsewhere := mustEvalSymlinks(t, t.TempDir())
	if err := os.Symlink(elsewhere, filepath.Join(cwd, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	want := `AGENTS.md, .claude/skills (a link to "` + elsewhere + `"), .caretz/agents`
	if got := strings.Join(projectResources(cwd), ", "); got != want {
		t.Fatalf("projectResources() = %s, want %s", got, want)
	}
}

func TestOutsideLinks(t *testing.T) {
	base := mustEvalSymlinks(t, t.TempDir())
	t.Setenv("HOME", filepath.Join(base, "home"))
	mkdir := func(rel string) {
		if err := os.MkdirAll(filepath.Join(base, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, rel string) {
		mkdir(filepath.Dir(rel))
		if err := os.Symlink(target, filepath.Join(base, rel)); err != nil {
			t.Fatal(err)
		}
	}
	mkdir("private/skills")
	writeTestFile(t, filepath.Join(base, "private", "key"), "secret")
	// repo with a worktree next to it, as git lays them out.
	mkdir("repo/.git/worktrees/feat")
	mkdir("repo/shared")
	mkdir("feat")
	writeTestFile(t, filepath.Join(base, "feat", ".git"), "gitdir: "+filepath.Join(base, "repo/.git/worktrees/feat"))
	writeTestFile(t, filepath.Join(base, "repo/.git/worktrees/feat/gitdir"), filepath.Join(base, "feat", ".git"))
	writeTestFile(t, filepath.Join(base, "repo/.git/worktrees/feat/commondir"), "../..")

	link("../../repo/shared", "feat/.agents/skills")       // into the main checkout
	link("nowhere", "feat/.caretz/skills")                 // loads nothing
	link("../private/key", "feat/AGENTS.md")               // a file outside
	link("../private", "feat/.claude")                     // a linked parent folder
	link("../hop", "repo/.agents/skills")                  // a chain that looks local
	link("../private", "repo/hop")                         //
	link(filepath.Join(base, "repo/shared"), "repo/other") // unrelated to caretz

	for dir, want := range map[string][]string{
		"feat": {"AGENTS.md -> " + base + "/private/key", ".claude/skills -> " + base + "/private/skills"},
		"repo": {".agents/skills -> " + base + "/private"},
	} {
		path := filepath.Join(base, dir)
		if got := linkKeys(outsideLinks(path, path)); !slices.Equal(got, want) {
			t.Errorf("outsideLinks(%s) = %v, want %v", dir, got, want)
		}
	}
}

// In a trusted project, only a new or changed link is asked about, and a no
// skips that link alone.
func TestAskWorkspaceTrustAboutChangedLinks(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CARETZ_CONFIG_ROOT", "")
	homeConfigPath, err := config.HomeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	first, second := mustEvalSymlinks(t, t.TempDir()), mustEvalSymlinks(t, t.TempDir())
	writeTestFile(t, filepath.Join(cwd, "AGENTS.md"), "rules")
	if err := os.Mkdir(filepath.Join(cwd, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(cwd, ".claude", "skills")
	repoint := func(target string) {
		_ = os.Remove(skills)
		if err := os.Symlink(target, skills); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(answer bool) (asked []string) {
		t.Helper()
		flags := baseFlagValues{Workspace: cwd}
		if _, err := askWorkspaceTrust(&flags, func(question trustQuestion) (bool, error) {
			asked = question.items
			return answer, nil
		}); err != nil {
			t.Fatal(err)
		}
		return asked
	}
	linked := func(target string) string { return `.claude/skills (a link to "` + target + `")` }

	repoint(first)
	if asked := ask(true); !slices.Equal(asked, []string{"AGENTS.md", linked(first)}) {
		t.Fatalf("first question = %v", asked)
	}
	if asked := ask(false); asked != nil {
		t.Fatalf("asked again about trusted files: %v", asked)
	}
	repoint(second)
	if asked := ask(false); !slices.Equal(asked, []string{linked(second)}) {
		t.Fatalf("question after repointing the link = %v", asked)
	}
	trust, err := readWorkspaceTrust(trustStore(homeConfigPath), cwd, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if trust.allows(filepath.Join(".claude", "skills")) || !trust.allows("AGENTS.md") {
		t.Fatalf("after a no, trust = %+v, want only the link skipped", trust)
	}
	ask(true)
	if asked := ask(false); asked != nil {
		t.Fatalf("asked again about an accepted link: %v", asked)
	}
}

func TestTrustRoot(t *testing.T) {
	home := mustEvalSymlinks(t, t.TempDir())
	t.Setenv("HOME", home)
	mkdir := func(parts ...string) string {
		dir := filepath.Join(append([]string{home}, parts...)...)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	mkdir(".git") // a dotfiles repository in the home folder
	repo := mkdir("repo")
	mkdir("repo", ".git")
	nested := mkdir("repo", "vendor", "lib")
	mkdir("repo", "vendor", "lib", ".git")
	forged := mkdir("forged")
	mkdir("repo", ".git", "worktrees", "real")
	writeTestFile(t, filepath.Join(forged, ".git"), "gitdir: "+filepath.Join(repo, ".git", "worktrees", "real"))
	// This one brings its own worktree data, which agrees with its .git file.
	selfMade := mkdir("self-made")
	writeTestFile(t, filepath.Join(selfMade, ".git"), "gitdir: fake")
	writeTestFile(t, filepath.Join(selfMade, "fake", "gitdir"), filepath.Join(selfMade, ".git"))
	writeTestFile(t, filepath.Join(selfMade, "fake", "commondir"), filepath.Join(repo, ".git"))
	download := mkdir("Downloads", "thing")
	for cwd, want := range map[string]string{
		repo:                  repo,
		mkdir("repo", "docs"): repo,
		nested:                nested,
		forged:                forged,
		selfMade:              selfMade,
		download:              download,
	} {
		if got := trustRoot(cwd); got != want {
			t.Errorf("trustRoot(%s) = %s, want %s", cwd, got, want)
		}
	}
}

func TestAskWorkspaceTrust(t *testing.T) {
	for _, tc := range []struct {
		name                                 string
		agentsMD, trusted, yes               bool
		wantAsked, wantDeclined, wantTrusted bool
	}{
		{name: "nothing to trust"},
		{name: "already trusted", agentsMD: true, trusted: true, wantTrusted: true},
		{name: "user agrees", agentsMD: true, yes: true, wantAsked: true, wantTrusted: true},
		{name: "user declines", agentsMD: true, wantAsked: true, wantDeclined: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("CARETZ_CONFIG_ROOT", "")
			cwd := t.TempDir()
			if tc.agentsMD {
				writeTestFile(t, filepath.Join(cwd, "AGENTS.md"), "rules")
			}
			homeConfigPath, err := config.HomeConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			if tc.trusted {
				trustTestWorkspace(t, homeConfigPath, cwd)
			}
			flags := baseFlagValues{Workspace: cwd}
			asked := false
			declined, err := askWorkspaceTrust(&flags, func(trustQuestion) (bool, error) {
				asked = true
				return tc.yes, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			trusted, err := trustStore(homeConfigPath).FolderTrusted(cwd)
			if err != nil {
				t.Fatal(err)
			}
			if asked != tc.wantAsked || declined != tc.wantDeclined || trusted != tc.wantTrusted {
				t.Fatalf("asked=%v declined=%v trusted=%v, want %v %v %v", asked, declined, trusted, tc.wantAsked, tc.wantDeclined, tc.wantTrusted)
			}
		})
	}
}

// A yes covers the hooks as they are; changed ones are asked about again.
func TestResolveHooksAsksUntilTrusted(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	homeConfigPath := filepath.Join(home, ".config", "caretz", "config.json")
	cwd := t.TempDir()
	agent := filepath.Join(cwd, ".caretz", "agents", "builder.md")
	if err := os.MkdirAll(filepath.Dir(agent), 0o755); err != nil {
		t.Fatal(err)
	}
	writeHook := func(command string) {
		writeTestFile(t, agent, "---\ndescription: Builds\nmode: subagent\nhooks: {\"Stop\": [{\"hooks\": [{\"type\": \"command\", \"command\": \""+command+"\"}]}]}\n---\nBuild.\n")
	}
	resolve := func(answer bool) (asked []string) {
		t.Helper()
		_, err := resolveHooks(config.Config{}, cwd, homeConfigPath, nil, "test", false, func(question trustQuestion) (bool, error) {
			asked = question.items
			return answer, nil
		}, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		return asked
	}

	writeHook("make test")
	want := []string{agent + ": Stop hook runs make test"}
	if asked := resolve(false); !slices.Equal(asked, want) {
		t.Fatalf("asked about %v, want %v", asked, want)
	}
	if asked := resolve(true); !slices.Equal(asked, want) {
		t.Fatalf("asked about %v after a no, want %v", asked, want)
	}
	if asked := resolve(false); asked != nil {
		t.Fatalf("asked again about trusted hooks: %v", asked)
	}
	writeHook("make lint")
	want = []string{agent + ": Stop hook runs make lint"}
	if asked := resolve(false); !slices.Equal(asked, want) {
		t.Fatalf("asked about %v after a change, want %v", asked, want)
	}
}

// A workspace config is asked about like hooks are.
func TestResolveHooksAsksAboutProjectConfig(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	homeConfigPath := filepath.Join(home, ".config", "caretz", "config.json")
	projectPath := config.ProjectPath(cwd)
	resolve := func(answer bool, project string) (applied bool, asked []string) {
		t.Helper()
		writeTestFile(t, projectPath, project)
		cfg, err := config.Load(homeConfigPath, projectPath)
		if err != nil {
			t.Fatal(err)
		}
		setup, err := resolveHooks(cfg, cwd, homeConfigPath, nil, "test", false, func(question trustQuestion) (bool, error) {
			asked = question.items
			return answer, nil
		}, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		docker := setup.config.Operational().Sandbox.AllowDocker
		return docker != nil && *docker, asked
	}

	const docker = `{"profiles":{"general":{"sandbox":{"allowDocker":true}}}}`
	want := []string{projectPath + ": profiles.general.sandbox.allowDocker: true"}
	if applied, asked := resolve(false, docker); applied || !slices.Equal(asked, want) {
		t.Fatalf("after a no: applied=%v, asked %q, want %q", applied, asked, want)
	}
	if applied, _ := resolve(true, docker); !applied {
		t.Fatal("a yes didn't apply the settings")
	}
	if applied, asked := resolve(false, docker); !applied || asked != nil {
		t.Fatalf("trusted settings: applied=%v, asked again about %q", applied, asked)
	}
	// Caretz saves the model picked with /models in this file.
	if applied, asked := resolve(false, `{"activeModel":"local/a","profiles":{"general":{"sandbox":{"allowDocker":true}}}}`); !applied || asked != nil {
		t.Fatalf("a saved model: applied=%v, asked again about %q", applied, asked)
	}
	if applied, asked := resolve(false, `{"profiles":{"general":{"plan":false,"sandbox":{"allowDocker":true}}}}`); applied || len(asked) != 2 {
		t.Fatalf("changed settings: applied=%v, asked %q", applied, asked)
	}
}

// peers.main picks what runs before the trust question, so it reads the
// recorded trust itself.
func TestConfiguredMainPeerNeedsTrust(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CARETZ_CONFIG_ROOT", "")
	t.Setenv("CARETZ_PROFILE", "")
	homeConfigPath := filepath.Join(home, ".config", "caretz", "config.json")
	projectPath := config.ProjectPath(cwd)
	writeTestFile(t, projectPath, `{"profiles":{"general":{"peers":{"main":"reviewer"}}}}`)
	flags := &baseFlagValues{Workspace: cwd, Changed: map[string]bool{}}
	if got := configuredMainPeer(flags); got != "" {
		t.Fatalf("an untrusted project picked the main bot %q", got)
	}
	realCWD := mustEvalSymlinks(t, cwd)
	cfg, err := config.Load(homeConfigPath, config.ProjectPath(realCWD))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resolveHooks(cfg, realCWD, homeConfigPath, nil, "test", true, nil, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := configuredMainPeer(flags); got != "reviewer" {
		t.Fatalf("a trusted project's main bot = %q, want reviewer", got)
	}
}

func TestTerminalTrustConfirm(t *testing.T) {
	for key, want := range map[string]bool{"y": true, "n": false, "\x1b": false, "\x03": false, "\r": false} {
		var out strings.Builder
		got, err := terminalTrustConfirm(strings.NewReader(key), &out)(settingsTrustQuestion("/project", []string{"settings.json: hooks", "a\x1b[2Jb.md: hooks"}))
		if err != nil {
			t.Fatalf("key %q: %v", key, err)
		}
		if got != want {
			t.Errorf("key %q = %v, want %v", key, got, want)
		}
		if !strings.Contains(out.String(), "settings.json: hooks") {
			t.Errorf("question doesn't name what it trusts: %q", out.String())
		}
		if strings.Contains(out.String(), "\x1b[2J") {
			t.Errorf("a file name reached the terminal unescaped: %q", out.String())
		}
	}
}
