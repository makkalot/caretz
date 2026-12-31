package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTrimClippedRune(t *testing.T) {
	for in, want := range map[string]string{
		"":                 "",
		"abc":              "abc",
		"ab日":              "ab日",
		"ab\xe6\x97":       "ab", // 日 without its last byte
		"ab\xf0\x9f\x99":   "ab", // 🙂 without its last byte
		"\xff\xfe\xfd\xfc": "\xff\xfe\xfd\xfc",
		"\x80\x80\x80\x80": "\x80\x80\x80\x80",
	} {
		if got := string(trimClippedRune([]byte(in))); got != want {
			t.Errorf("trimClippedRune(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSessionAccessFollowsResolvedLocation(t *testing.T) {
	workspace, external := t.TempDir(), t.TempDir()
	local := filepath.Join(workspace, "state", "sessions")
	private := filepath.Join(external, "sessions")
	c := Config{SessionPaths: []string{local, private}, HiddenPaths: []string{local}, ReadOnlyPaths: []string{filepath.Join(workspace, "other")}}
	p := c.ForWorkspace(workspace)
	if !slices.Contains(p.ReadOnlyPaths, ToolOutputDir(workspace)) {
		t.Fatal("workspace tool output is not read-only")
	}
	if !slices.Contains(p.ReadOnlyPaths, local) || !slices.Contains(p.ReadOnlyPaths, filepath.Join(workspace, ".caretz", "sessions")) || !slices.Contains(p.ReadOnlyPaths, filepath.Join(workspace, ".caretz", "agents")) || !slices.Contains(p.HiddenPaths, private) || !slices.Contains(p.HiddenPaths, local) {
		t.Fatalf("policy=%#v", p)
	}
	if len(c.HiddenPaths) != 1 {
		t.Fatal("base policy mutated")
	}
	alias := filepath.Join(workspace, "external-state")
	if err := os.Symlink(external, alias); err != nil {
		t.Fatal(err)
	}
	aliased := filepath.Join(alias, "sessions")
	p = (Config{SessionPaths: []string{aliased}}).ForWorkspace(workspace)
	if !slices.Contains(p.HiddenPaths, aliased) || slices.Contains(p.ReadOnlyPaths, aliased) {
		t.Fatalf("external alias became public: %#v", p)
	}
	p = c.ForWorkspace(external)
	if !slices.Contains(p.HiddenPaths, local) || !slices.Contains(p.ReadOnlyPaths, private) {
		t.Fatalf("workspace switch=%#v", p)
	}
}
