package safefile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// tree returns a resolved temporary directory holding the given files.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func at(t *testing.T, base, rel string) Path {
	t.Helper()
	path, err := At(base, rel)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func wantFile(t *testing.T, path, want string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != want {
		t.Errorf("%s = %q, error %v; want %q", path, data, err, want)
	}
}

func TestPathReadsWritesAndLists(t *testing.T) {
	dir := tree(t, map[string]string{"b/two": "2", "b/one": "a longer first version"})
	if data, err := at(t, dir, "b/two").ReadFile(); err != nil || string(data) != "2" {
		t.Fatalf("read %q, error %v", data, err)
	}
	if err := at(t, dir, "b/one").WriteFile([]byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(dir, "b/one"), "short")
	if err := at(t, filepath.Join(dir, "missing", "base"), "new/file").WriteFile([]byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	created := filepath.Join(dir, "missing/base/new/file")
	wantFile(t, created, "new")
	if info, err := os.Stat(created); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("created file mode %v, error %v", info.Mode(), err)
	}
	entries, err := at(t, dir, "b").ReadDir()
	if err != nil || len(entries) != 2 || entries[0].Name() != "one" || entries[1].Name() != "two" {
		t.Errorf("entries %v, error %v", entries, err)
	}
	if entries, err := at(t, dir, ".").ReadDir(); err != nil || len(entries) != 2 {
		t.Errorf("base entries %v, error %v", entries, err)
	}
}

func TestMkdirAll(t *testing.T) {
	dir := tree(t, map[string]string{"file": "x"})
	outside := tree(t, nil)
	for range 2 { // an existing directory is fine
		if err := at(t, dir, "a/b/c").MkdirAll(); err != nil {
			t.Fatal(err)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "a/b/c")); err != nil || !info.IsDir() {
		t.Fatalf("a/b/c = %v, error %v", info, err)
	}
	if err := at(t, dir, "file").MkdirAll(); err == nil {
		t.Error("a file passed as a directory")
	}
	symlink(t, outside, filepath.Join(dir, "link"))
	for _, rel := range []string{"link", "link/new"} {
		if err := at(t, dir, rel).MkdirAll(); !errors.Is(err, ErrSymlink) {
			t.Errorf("MkdirAll(%s) = %v, want ErrSymlink", rel, err)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("created %v through a link, error %v", entries, err)
	}
}

func TestUpdateUsesOneFile(t *testing.T) {
	dir := tree(t, map[string]string{"file": "original text"})
	path := at(t, dir, "file")
	stop := errors.New("stop")
	if err := path.Update(func([]byte) ([]byte, error) { return nil, stop }); !errors.Is(err, stop) {
		t.Fatalf("error = %v", err)
	}
	wantFile(t, filepath.Join(dir, "file"), "original text")

	// Replacing the name mid-update must not redirect the write.
	outside := tree(t, map[string]string{"secret": "secret"})
	err := path.Update(func(data []byte) ([]byte, error) {
		if err := os.Rename(filepath.Join(dir, "file"), filepath.Join(dir, "moved")); err != nil {
			return nil, err
		}
		symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "file"))
		return []byte(strings.ToUpper(string(data[:8]))), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantFile(t, filepath.Join(dir, "moved"), "ORIGINAL")
	wantFile(t, filepath.Join(outside, "secret"), "secret")
}

func TestPathRefusesLinksPlacedAfterItWasLocated(t *testing.T) {
	for _, swapped := range []string{"a", "a/b", "a/b/file"} {
		t.Run(swapped, func(t *testing.T) {
			dir := tree(t, map[string]string{"a/b/file": "inside"})
			outside := tree(t, map[string]string{"b/file": "secret", "file": "secret"})
			path := at(t, dir, "a/b/file")
			list := at(t, dir, "a/b")

			target := map[string]string{"a": outside, "a/b": outside, "a/b/file": filepath.Join(outside, "file")}[swapped]
			if err := os.Rename(filepath.Join(dir, swapped), filepath.Join(dir, "old")); err != nil {
				t.Fatal(err)
			}
			symlink(t, target, filepath.Join(dir, swapped))

			if data, err := path.ReadFile(); !errors.Is(err, ErrSymlink) {
				t.Errorf("read %q, error %v", data, err)
			}
			if err := path.WriteFile([]byte("bad"), 0o644); !errors.Is(err, ErrSymlink) {
				t.Errorf("write error %v", err)
			}
			if err := path.Update(func([]byte) ([]byte, error) { return []byte("bad"), nil }); !errors.Is(err, ErrSymlink) {
				t.Errorf("update error %v", err)
			}
			if swapped != "a/b/file" {
				if _, err := list.ReadDir(); !errors.Is(err, ErrSymlink) {
					t.Errorf("list error %v", err)
				}
			}
			wantFile(t, filepath.Join(outside, "b/file"), "secret")
			wantFile(t, filepath.Join(outside, "file"), "secret")
		})
	}
}

func TestWriteDoesNotCreateThroughDanglingLinks(t *testing.T) {
	dir, outside := tree(t, nil), tree(t, nil)
	symlink(t, filepath.Join(outside, "new"), filepath.Join(dir, "file"))
	symlink(t, filepath.Join(outside, "newdir"), filepath.Join(dir, "sub"))
	for _, rel := range []string{"file", "sub/file"} {
		if err := at(t, dir, rel).WriteFile([]byte("bad"), 0o644); !errors.Is(err, ErrSymlink) {
			t.Errorf("%s: error %v", rel, err)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Errorf("created outside: %v, error %v", entries, err)
	}
}

func TestProtectedFilesAreMatchedByIdentity(t *testing.T) {
	dir := tree(t, map[string]string{"private/config.json": "secret", "history/events": "log", "open": "ok"})
	config := filepath.Join(dir, "private/config.json")
	if err := os.Link(config, filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	reach := []string{"private/config.json", "hardlink", "history/events", "history"}
	// Case-insensitive filesystems, the macOS default, open this too.
	if _, err := os.Stat(filepath.Join(dir, "PRIVATE/CONFIG.json")); err == nil {
		reach = append(reach, "PRIVATE/CONFIG.json", "History/events")
	}
	protect := []string{config, filepath.Join(dir, "history"), filepath.Join(dir, "missing")}
	for _, rel := range reach {
		if data, err := at(t, dir, rel).Protect(protect...).ReadFile(); !errors.Is(err, ErrProtected) {
			t.Errorf("%s: read %q, error %v", rel, data, err)
		}
		if err := at(t, dir, rel).Protect(protect...).WriteFile([]byte("bad"), 0o644); !errors.Is(err, ErrProtected) && !errors.Is(err, unix.EISDIR) {
			t.Errorf("%s: write error %v", rel, err)
		}
	}
	if err := at(t, dir, "history/new").Protect(protect...).WriteFile([]byte("bad"), 0o644); !errors.Is(err, ErrProtected) {
		t.Errorf("new file in a protected directory: error %v", err)
	}
	wantFile(t, config, "secret")
	if _, err := at(t, dir, "open").Protect(protect...).ReadFile(); err != nil {
		t.Error(err)
	}
}

func TestOpenReportsWhatIsThere(t *testing.T) {
	dir := tree(t, map[string]string{"file": "x"})
	if err := unix.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for rel, want := range map[string]error{"fifo": ErrNotRegular, ".": unix.EISDIR, "missing": fs.ErrNotExist, "file/below": unix.ENOTDIR} {
			if _, err := at(t, dir, rel).ReadFile(); !errors.Is(err, want) {
				t.Errorf("%s: error %v, want %v", rel, err, want)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("opening a FIFO blocked")
	}
}

func TestPathPassesThroughUnreadableDirectories(t *testing.T) {
	dir := tree(t, map[string]string{"home/me/file": "x"})
	home := filepath.Join(dir, "home")
	if err := os.Chmod(home, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(home, 0o755) })
	for _, path := range []Path{at(t, dir, "home/me/file"), at(t, home, "me/file")} {
		if _, err := path.ReadFile(); err != nil {
			t.Error(err)
		}
	}
}

func TestAtRejectsPathsOutsideItsBase(t *testing.T) {
	for _, tc := range [][2]string{{"/base", "../x"}, {"/base", "/x"}, {"base", "x"}} {
		if path, err := At(tc[0], tc[1]); err == nil {
			t.Errorf("At(%q, %q) = %s", tc[0], tc[1], path)
		}
	}
}

func TestContainedAccessStaysInside(t *testing.T) {
	dir := tree(t, map[string]string{"real/file": "inside"})
	outside := tree(t, map[string]string{"file": "secret"})
	symlink(t, "real/file", filepath.Join(dir, "alias"))
	symlink(t, outside, filepath.Join(dir, "out"))
	if data, err := ReadContained(dir, "alias"); err != nil || string(data) != "inside" {
		t.Errorf("link inside: %q, error %v", data, err)
	}
	for _, rel := range []string{"out/file", "../" + filepath.Base(outside) + "/file"} {
		if data, err := ReadContained(dir, rel); err == nil {
			t.Errorf("%s: read %q", rel, data)
		}
	}
	var seen []string
	if err := WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(dir, path)
		seen = append(seen, rel)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(seen, " "); got != ". alias out real real/file" {
		t.Errorf("walked %q", got)
	}
}
