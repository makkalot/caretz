package story

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/memory"
)

// Trust records that I trusted the project in the folder rel, "." for the
// workspace itself, in an earlier session. It covers the files the project
// brings, not its hooks or allow rules.
func (g *Given) Trust(rel string) *Given {
	g.s.t.Helper()
	text := "I trust this project"
	if rel != "." {
		text = fmt.Sprintf("I trust the project in %q", rel)
	}
	g.s.record(phaseGiven, text, nil)
	store := hooks.TrustStore{Path: hooks.TrustStorePath(filepath.Join(g.s.Env.Home, ".config", "caretz", "config.json"))}
	if err := store.TrustFolder(g.s.path(rel)); err != nil {
		g.s.t.Fatal(err)
	}
	return g
}

// ProjectMemoryPlaceholder stands for the memory folder of the project caretz
// works in, in scripted tool arguments, so a .feature file never shows a
// temporary path or project key.
const ProjectMemoryPlaceholder = "$PROJECT_MEMORY"

// NoConfigRoot runs caretz without --config-root from now on, so it keeps
// its config and memory under ~/.config/caretz, as on a developer's machine.
func (g *Given) NoConfigRoot() *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, "caretz keeps its config in my home folder, with no --config-root", nil)
	g.s.Env.NoConfigRoot = true
	return g
}

// GitRepo makes the folder rel, relative to the project, a git repository
// with one commit. "." is the project itself.
func (g *Given) GitRepo(rel string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("the folder %q is a git repository", rel), nil)
	dir := g.s.path(rel)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		g.s.t.Fatal(err)
	}
	g.s.git(dir, "init", "-q")
	g.s.git(dir, "commit", "-q", "--allow-empty", "-m", "init")
	return g
}

// GitWorktree adds a linked worktree of the repository repo at rel, the way
// `git worktree add` does.
func (g *Given) GitWorktree(repo, rel string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("%q is a git worktree of %q", rel, repo), nil)
	g.s.git(g.s.path(repo), "worktree", "add", "-q", "-b", "wt-"+filepath.Base(rel), g.s.path(rel))
	return g
}

// GitClone clones the repository repo into rel.
func (g *Given) GitClone(repo, rel string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("%q is a clone of %q", rel, repo), nil)
	g.s.git(g.s.path("."), "clone", "-q", g.s.path(repo), g.s.path(rel))
	return g
}

// GitSubmodule adds the repository source to repo as a submodule at rel,
// relative to repo.
func (g *Given) GitSubmodule(repo, source, rel string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("%q has %q as a git submodule at %q", repo, source, rel), nil)
	g.s.git(g.s.path(repo), "-c", "protocol.file.allow=always", "submodule", "add", "-q", g.s.path(source), rel)
	return g
}

// Symlink makes rel a symbolic link to target, both relative to the project.
func (g *Given) Symlink(rel, target string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("%q is a link to %q", rel, target), nil)
	if err := os.Symlink(g.s.path(target), g.s.path(rel)); err != nil {
		g.s.t.Fatal(err)
	}
	return g
}

// ProjectMemoryFile writes a file of the project's memory folder, the one a
// session started in the current folder uses.
func (g *Given) ProjectMemoryFile(rel, content string) *Given {
	g.s.t.Helper()
	g.s.record(phaseGiven, fmt.Sprintf("the project's memory file %q contains:", rel), &content)
	writeFile(g.s.t, filepath.Join(g.s.projectMemoryDir(), rel), content)
	return g
}

// In makes later runs start in rel, relative to the project, and give it as
// their workspace; "." is the project itself.
func (w *When) In(rel string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, fmt.Sprintf("I work in %q", rel), nil)
	w.s.Env.Dir = w.s.path(rel)
	return w
}

// Move renames the folder from to to, both relative to the project.
func (w *When) Move(from, to string) *When {
	w.s.t.Helper()
	w.s.record(phaseWhen, fmt.Sprintf("I move %q to %q", from, to), nil)
	if err := os.Rename(w.s.path(from), w.s.path(to)); err != nil {
		w.s.t.Fatal(err)
	}
	return w
}

// ProjectMemoryFile checks a file of the project's memory folder.
func (th *Then) ProjectMemoryFile(rel string, m Matcher) *Then {
	th.s.t.Helper()
	subject := fmt.Sprintf("the project's memory file %q", rel)
	data, err := os.ReadFile(filepath.Join(th.s.projectMemoryDir(), rel))
	if err != nil {
		th.s.record(phaseThen, subject+" "+m.desc, nil)
		th.s.t.Fatalf("expected %s %s: %v", subject, m.desc, err)
	}
	th.assert(subject, string(data), m)
	return th
}

// ProjectMemoryMissing fails if a file of the project's memory folder exists.
func (th *Then) ProjectMemoryMissing(rel string) *Then {
	th.s.t.Helper()
	th.s.record(phaseThen, fmt.Sprintf("the project's memory file %q does not exist", rel), nil)
	if _, err := os.Stat(filepath.Join(th.s.projectMemoryDir(), rel)); err == nil {
		th.s.t.Fatalf("expected %s not to exist", rel)
	}
	return th
}

// path resolves rel against the project.
func (s *Story) path(rel string) string {
	return filepath.Join(s.Env.Workspace, rel)
}

// projectMemoryDir is the memory folder of the project a session started in
// the current folder uses: <memory root>/projects/<project key>.
func (s *Story) projectMemoryDir() string {
	root := filepath.Join(s.Env.ConfigRoot, "memory")
	if s.Env.NoConfigRoot {
		root = filepath.Join(s.Env.Home, ".config", "caretz", "memory")
	}
	return filepath.Join(root, "projects", memory.ProjectKey(s.Env.WorkDir()))
}

// git runs git in dir with an isolated config, failing the test on error.
func (s *Story) git(dir string, args ...string) {
	s.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"HOME="+s.Env.Home, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=caretz-e2e", "GIT_AUTHOR_EMAIL=e2e@example.invalid",
		"GIT_COMMITTER_NAME=caretz-e2e", "GIT_COMMITTER_EMAIL=e2e@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("git %s in %s: %v\n%s", strings.Join(args, " "), dir, err, out)
	}
}
