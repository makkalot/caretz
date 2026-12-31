// Package testutil provides helpers shared by unit and end-to-end tests.
package testutil

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// NoGitSkipReason reports why a test requiring a Git-free directory must skip.
func NoGitSkipReason(t testing.TB, dir string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	for {
		marker := filepath.Join(dir, ".git")
		if _, err := os.Lstat(marker); err == nil {
			return fmt.Sprintf("ancestor .git found at %s; the no-git case can't be tested here (e.g. Codex sandbox)", marker)
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
