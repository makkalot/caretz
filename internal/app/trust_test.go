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
	if err := os.Symlink("/elsewhere", filepath.Join(cwd, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	want := `AGENTS.md, .claude/skills (a link to "/elsewhere"), .caretz/agents`
	if got := strings.Join(projectResources(cwd), ", "); got != want {
		t.Fatalf("projectResources() = %s, want %s", got, want)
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
	download := mkdir("Downloads", "thing")
	for cwd, want := range map[string]string{
		repo:                  repo,
		mkdir("repo", "docs"): repo,
		nested:                nested,
		forged:                forged,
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
	want := []string{agent + ": hooks"}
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
	if asked := resolve(false); !slices.Equal(asked, want) {
		t.Fatalf("asked about %v after a change, want %v", asked, want)
	}
}

func TestTerminalTrustConfirm(t *testing.T) {
	for key, want := range map[string]bool{"y": true, "n": false, "\x1b": false, "\x03": false, "\r": false} {
		var out strings.Builder
		got, err := terminalTrustConfirm(strings.NewReader(key), &out)(hooksTrustQuestion("/project", []string{"settings.json: hooks", "a\x1b[2Jb.md: hooks"}))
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
