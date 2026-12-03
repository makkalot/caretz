package memory

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// linkWorktree lays out a linked worktree of main at wt the way git does.
func linkWorktree(t *testing.T, main, wt, name string) {
	t.Helper()
	gitDir := filepath.Join(main, ".git", "worktrees", name)
	writeFile(t, filepath.Join(wt, ".git"), "gitdir: "+gitDir+"\n")
	writeFile(t, filepath.Join(gitDir, "gitdir"), filepath.Join(wt, ".git")+"\n")
	writeFile(t, filepath.Join(gitDir, "commondir"), "../..\n")
}

func TestProjectKeySharedByWorktreesAndSubfolders(t *testing.T) {
	root := realDir(t)
	main := filepath.Join(root, "caretz")
	if err := os.MkdirAll(filepath.Join(main, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(root, "caretz-worktrees", "memory")
	linkWorktree(t, main, wt, "memory")
	sub := filepath.Join(main, "internal", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	want := ProjectKey(main)
	if got := ProjectKey(wt); got != want {
		t.Fatalf("worktree key = %q, want main checkout's %q", got, want)
	}
	if got := ProjectKey(sub); got != want {
		t.Fatalf("subfolder key = %q, want %q", got, want)
	}
	if !strings.Contains(want, "-caretz-") {
		t.Fatalf("key %q should read as the project path", want)
	}
}

func TestProjectKeyIgnoresForgedWorktree(t *testing.T) {
	root := realDir(t)
	victim := filepath.Join(root, "private")
	if err := os.MkdirAll(filepath.Join(victim, ".git", "worktrees", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(victim, ".git", "worktrees", "x", "commondir"), "../..\n")
	writeFile(t, filepath.Join(victim, ".git", "worktrees", "x", "gitdir"), filepath.Join(root, "elsewhere", ".git")+"\n")
	clone := filepath.Join(root, "clone")
	writeFile(t, filepath.Join(clone, ".git"), "gitdir: "+filepath.Join(victim, ".git", "worktrees", "x")+"\n")

	if ProjectKey(clone) == ProjectKey(victim) {
		t.Fatal("a .git file that the repository doesn't point back at must not share that repository's memory")
	}
}

func TestProjectKeyWithoutGitUsesWorkspace(t *testing.T) {
	root := realDir(t)
	a, b := filepath.Join(root, "a-b", "c"), filepath.Join(root, "a", "b-c")
	for _, dir := range []string{a, b} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if ProjectKey(a) == ProjectKey(b) {
		t.Fatalf("paths that read alike must get different keys: %q", ProjectKey(a))
	}
}

func TestResolve(t *testing.T) {
	home := filepath.Join("/h", ".config", "caretz")
	workspace := realDir(t)

	scope := Resolve(home, filepath.Join(workspace, ".caretz"), false, workspace)
	if scope.Root != filepath.Join(home, "memory") {
		t.Fatalf("root = %q", scope.Root)
	}
	if scope.Dir != filepath.Join(home, "memory", "projects", ProjectKey(workspace)) {
		t.Fatalf("dir = %q", scope.Dir)
	}
	if got, err := scope.PeerDir("reviewer"); err != nil || got != filepath.Join(scope.Dir, "peers", "reviewer") {
		t.Fatalf("peer dir = %q, %v", got, err)
	}
	for _, bad := range []string{"", "..", "../x", "a/b", "/abs"} {
		if _, err := scope.PeerDir(bad); err == nil {
			t.Fatalf("PeerDir(%q) should be refused", bad)
		}
	}

	scope = Resolve(home, "/bots/support", true, workspace)
	if scope.Root != "/bots/support/memory" || scope.Dir != "/bots/support/memory" {
		t.Fatalf("config-root scope = %+v", scope)
	}
}

func TestLoadAndPrompt(t *testing.T) {
	dir := t.TempDir()
	snapshot, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !snapshot.Empty() || snapshot.Prompt() != "" {
		t.Fatalf("missing files should load as empty: %+v", snapshot)
	}

	writeFile(t, filepath.Join(dir, ProjectFile), "# Project memory\n\n- Run make test. (2026-12-03)\n")
	snapshot, err = Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	prompt := snapshot.Prompt()
	if !strings.Contains(prompt, "<project_memory>\n# Project memory\n\n- Run make test. (2026-12-03)\n</project_memory>") {
		t.Fatalf("prompt = %q", prompt)
	}
	if strings.Contains(prompt, "<user_memory>") {
		t.Fatalf("empty user.md should be left out: %q", prompt)
	}
}
