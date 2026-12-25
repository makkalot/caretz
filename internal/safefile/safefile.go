// Package safefile opens files whose path a model, a repository, or a
// sandboxed command can influence.
//
// Checking a path and then opening it by name is two lookups, and a background
// command can replace a directory with a link in between. The helpers here make
// the check part of the open.
//
//   - Path is strict: it walks from a trusted directory one component at a time
//     and refuses every link. File tools use it.
//   - ReadContained and WalkDir may follow links, but never out of the
//     directory they are given.
//
// The file access rule in internal/codecheck keeps other packages from opening
// files directly without a stated reason.
package safefile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var (
	ErrSymlink    = errors.New("symlink in path not allowed")
	ErrProtected  = errors.New("protected path")
	ErrNotRegular = errors.New("not a regular file")
)

// Path is a location below a trusted directory. Opening it never follows a
// link below that directory.
type Path struct {
	base      string
	parts     []string
	protected []fs.FileInfo
}

// At locates rel below base. base must be absolute, with its links resolved,
// and nothing untrusted may be able to replace it or its ancestors. The part
// of base that doesn't exist yet is walked like rel.
func At(base, rel string) (Path, error) {
	if !filepath.IsAbs(base) {
		return Path{}, fmt.Errorf("base directory %q is not absolute", base)
	}
	rel = filepath.Clean(rel)
	if !filepath.IsLocal(rel) {
		return Path{}, fmt.Errorf("path %q leaves its base directory", rel)
	}
	base = filepath.Clean(base)
	for base != filepath.Dir(base) {
		if _, err := os.Lstat(base); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		rel = filepath.Join(filepath.Base(base), rel)
		base = filepath.Dir(base)
	}
	var parts []string
	if rel != "." {
		parts = strings.Split(rel, string(filepath.Separator))
	}
	return Path{base: base, parts: parts}, nil
}

// In is At for a trusted directory that may itself be reached through links.
func In(dir, rel string) (Path, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Path{}, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return Path{}, err
	}
	return At(dir, rel)
}

func (p Path) String() string {
	return filepath.Join(append([]string{p.base}, p.parts...)...)
}

// Protect makes opening p fail when it reaches one of paths. Files are compared
// by identity, so another spelling, a hard link, or a directory moved into
// place doesn't get around it. Paths that don't exist are ignored.
func (p Path) Protect(paths ...string) Path {
	p.protected = slices.Clone(p.protected)
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			p.protected = append(p.protected, info)
		}
	}
	return p
}

// Open opens a regular file for reading.
func (p Path) Open() (*os.File, error) {
	return p.openRegular(unix.O_RDONLY, 0, false)
}

func (p Path) ReadFile() ([]byte, error) {
	file, err := p.Open()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	return data, errors.Join(err, file.Close())
}

// ReadDir lists a directory, sorted by name.
func (p Path) ReadDir() ([]fs.DirEntry, error) {
	dir, err := p.open(unix.O_RDONLY|unix.O_DIRECTORY, 0, false)
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, errors.Join(err, dir.Close())
}

// WriteFile replaces a file's content, creating the file with perm and its
// missing parent directories.
func (p Path) WriteFile(data []byte, perm fs.FileMode) error {
	file, err := p.openRegular(unix.O_WRONLY|unix.O_CREAT, perm, true)
	if err != nil {
		return err
	}
	return errors.Join(replaceContent(file, data), file.Close())
}

// MkdirAll creates the directory and its missing parents.
func (p Path) MkdirAll() error {
	// Opening "." inside the directory makes the directory itself a parent.
	p.parts = append(slices.Clone(p.parts), ".")
	dir, err := p.open(searchDirectory, 0, true)
	if err != nil {
		return err
	}
	return dir.Close()
}

// Update replaces an existing file's content with change's result, reading and
// writing the same open file. An error from change leaves the file as it was.
func (p Path) Update(change func([]byte) ([]byte, error)) error {
	file, err := p.openRegular(unix.O_RDWR, 0, false)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(file)
	if err == nil {
		data, err = change(data)
	}
	if err == nil {
		err = replaceContent(file, data)
	}
	return errors.Join(err, file.Close())
}

func replaceContent(file *os.File, data []byte) error {
	if err := file.Truncate(0); err != nil {
		return err
	}
	_, err := file.WriteAt(data, 0)
	return err
}

func (p Path) openRegular(flags int, perm fs.FileMode, makeParents bool) (*os.File, error) {
	// O_NONBLOCK keeps a FIFO from blocking the open.
	file, err := p.open(flags|unix.O_NONBLOCK, perm, makeParents)
	if err != nil {
		return nil, err
	}
	if err := requireRegular(file); err != nil {
		return nil, errors.Join(p.fail(err), file.Close())
	}
	return file, nil
}

func requireRegular(file *os.File) error {
	info, err := file.Stat()
	switch {
	case err != nil:
		return err
	case info.IsDir():
		return unix.EISDIR
	case !info.Mode().IsRegular():
		return ErrNotRegular
	}
	return nil
}

func (p Path) open(flags int, perm fs.FileMode, makeParents bool) (*os.File, error) {
	if len(p.parts) == 0 {
		return p.step(nil, p.base, flags, perm)
	}
	var dir *os.File
	defer func() {
		if dir != nil {
			_ = dir.Close()
		}
	}()
	for i, name := range p.parts {
		if i == 0 {
			// Opening the trusted directory itself could need read access
			// that only its child grants, such as /home on some systems.
			name = filepath.Join(p.base, name)
		}
		if i == len(p.parts)-1 {
			return p.step(dir, name, flags, perm)
		}
		next, err := p.step(dir, name, searchDirectory, 0)
		if makeParents && errors.Is(err, fs.ErrNotExist) {
			if err := unix.Mkdirat(fdOf(dir), name, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
				return nil, p.fail(err)
			}
			next, err = p.step(dir, name, searchDirectory, 0)
		}
		if err != nil {
			return nil, err
		}
		if dir != nil {
			_ = dir.Close()
		}
		dir = next
	}
	panic("unreachable")
}

// step opens name relative to dir, or by its full path when dir is nil.
func (p Path) step(dir *os.File, name string, flags int, perm fs.FileMode) (*os.File, error) {
	file, err := openNoFollow(dir, name, flags, perm)
	if err != nil {
		return nil, p.fail(err)
	}
	if len(p.protected) == 0 {
		return file, nil
	}
	info, err := file.Stat()
	if err == nil && slices.ContainsFunc(p.protected, func(other fs.FileInfo) bool { return os.SameFile(info, other) }) {
		err = ErrProtected
	}
	if err != nil {
		return nil, errors.Join(p.fail(err), file.Close())
	}
	return file, nil
}

func (p Path) fail(err error) error {
	return &fs.PathError{Op: "open", Path: p.String(), Err: err}
}

// OpenDirAt opens the directory name inside parent without following a link,
// creating it with perm first when create is set.
func OpenDirAt(parent *os.File, name string, create bool, perm fs.FileMode) (*os.File, error) {
	if create {
		if err := unix.Mkdirat(fdOf(parent), name, uint32(perm.Perm())); err != nil && !errors.Is(err, unix.EEXIST) {
			return nil, err
		}
	}
	return openNoFollow(parent, name, unix.O_RDONLY|unix.O_DIRECTORY, 0)
}

func openNoFollow(dir *os.File, name string, flags int, perm fs.FileMode) (*os.File, error) {
	var fd int
	for {
		var err error
		fd, err = unix.Openat(fdOf(dir), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, uint32(perm.Perm()))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			// Systems disagree on the error for a link, so look at it.
			var stat unix.Stat_t
			if unix.Fstatat(fdOf(dir), name, &stat, unix.AT_SYMLINK_NOFOLLOW) == nil && stat.Mode&unix.S_IFMT == unix.S_IFLNK {
				err = ErrSymlink
			}
			return nil, err
		}
		break
	}
	if flags&unix.O_NONBLOCK != 0 {
		if err := unix.SetNonblock(fd, false); err != nil {
			return nil, errors.Join(err, unix.Close(fd))
		}
	}
	fullName := name
	if dir != nil {
		fullName = filepath.Join(dir.Name(), name)
	}
	return os.NewFile(uintptr(fd), fullName), nil
}

func fdOf(dir *os.File) int {
	if dir == nil {
		return unix.AT_FDCWD
	}
	return int(dir.Fd())
}

// ReadContained reads the regular file rel below dir. It follows relative
// links, but fails when one leads out of dir.
func ReadContained(dir, rel string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	file, err := root.OpenFile(rel, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	if err := requireRegular(file); err != nil {
		return nil, &fs.PathError{Op: "read", Path: rel, Err: err}
	}
	return io.ReadAll(file)
}

// WalkDir walks the tree at dir like filepath.WalkDir, giving visit full paths.
// It never lists a directory outside dir.
func WalkDir(dir string, visit fs.WalkDirFunc) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return visit(dir, nil, err)
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		return visit(filepath.Join(dir, filepath.FromSlash(path)), entry, err)
	})
}
