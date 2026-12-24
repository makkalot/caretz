// Package files is caretz's default memory store: two Markdown files per
// memory set, user.md and memory.md, that a person can read and edit.
//
// Each entry is a bullet ("- ") ending with the date it was written, with
// longer entries continued on indented lines below it. "## " headings group
// entries into sections. Changes touch only the entries they match, so
// anything else a person writes in the files stays as it is.
package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/makkalot/caretz/lib/memory"
)

const (
	// UserFile holds how the user likes to work.
	UserFile = "user.md"
	// ProjectFile holds facts about the project.
	ProjectFile = "memory.md"

	// DefaultUserLimit and DefaultProjectLimit cap each file, in characters.
	// The cap makes the model merge and prune entries instead of letting
	// memory grow into a log.
	DefaultUserLimit    = 2000
	DefaultProjectLimit = 6000
)

// Options configures a Store.
type Options struct {
	// Root is the folder that holds every memory set.
	Root string
	// PerProject keeps each project's set in Root/projects/<Scope.Project>.
	// Without it, Root holds a single set, as for a --config-root that
	// already belongs to one deployment.
	PerProject bool
	// UserLimit and ProjectLimit cap each file in characters; 0 uses the
	// defaults.
	UserLimit, ProjectLimit int
	// Now dates new entries; nil uses time.Now.
	Now func() time.Time
}

// Store keeps memory in Markdown files. It implements memory.Store and
// memory.Files.
type Store struct{ opts Options }

var (
	_ memory.Store    = (*Store)(nil)
	_ memory.Files    = (*Store)(nil)
	_ memory.Limits   = (*Store)(nil)
	_ memory.Searcher = (*Store)(nil)
)

// Limits implements memory.Limits.
func (s *Store) Limits(memory.Scope) (user, project int) {
	return s.opts.UserLimit, s.opts.ProjectLimit
}

// New returns a Store with opts.
func New(opts Options) *Store {
	if opts.UserLimit <= 0 {
		opts.UserLimit = DefaultUserLimit
	}
	if opts.ProjectLimit <= 0 {
		opts.ProjectLimit = DefaultProjectLimit
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Store{opts: opts}
}

// Dir is the folder that holds scope's memory set.
func (s *Store) Dir(scope memory.Scope) (string, error) {
	dir := s.opts.Root
	if s.opts.PerProject {
		if !memory.ValidName(scope.Project) {
			return "", fmt.Errorf("invalid memory project key %q", scope.Project)
		}
		dir = filepath.Join(dir, "projects", scope.Project)
	}
	if owner := scope.Owner; !owner.IsZero() {
		folder, ok := ownerFolders[owner.Kind]
		if !ok {
			return "", fmt.Errorf("unknown memory owner kind %q", owner.Kind)
		}
		if !memory.ValidName(owner.Name) {
			return "", fmt.Errorf("invalid memory owner name %q", owner.Name)
		}
		dir = filepath.Join(dir, folder, owner.Name)
	}
	return dir, nil
}

// ownerFolders is the folder, inside a memory set, that holds each kind of
// owner's memory.
var ownerFolders = map[memory.OwnerKind]string{
	memory.OwnerBot:     "peers",
	memory.OwnerChannel: "channels",
}

// Paths implements memory.Files. It returns "" for both when scope is invalid.
func (s *Store) Paths(scope memory.Scope) (user, project string) {
	dir, err := s.Dir(scope)
	if err != nil {
		return "", ""
	}
	return filepath.Join(dir, UserFile), filepath.Join(dir, ProjectFile)
}

// ProtectedRoots implements memory.Files.
func (s *Store) ProtectedRoots() []string { return []string{s.opts.Root} }

// Recall implements memory.Store. Missing files are empty.
func (s *Store) Recall(_ context.Context, scope memory.Scope) (memory.Recall, error) {
	dir, err := s.Dir(scope)
	if err != nil {
		return memory.Recall{}, err
	}
	user, err := readFile(filepath.Join(dir, UserFile))
	if err != nil {
		return memory.Recall{}, err
	}
	project, err := readFile(filepath.Join(dir, ProjectFile))
	if err != nil {
		return memory.Recall{}, err
	}
	return memory.Recall{User: strings.TrimSpace(user), Project: strings.TrimSpace(project)}, nil
}

func readFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read memory %s: %w", path, err)
	}
	return string(data), nil
}

// Apply implements memory.Store. It holds a lock on the memory set while it
// reads, changes and writes the files, so sessions writing at once each see
// the other's changes, and replaces each file in one rename.
func (s *Store) Apply(_ context.Context, scope memory.Scope, ops []memory.Op) error {
	if len(ops) == 0 {
		return nil
	}
	dir, err := s.Dir(scope)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create memory folder: %w", err)
	}
	unlock, err := lockDir(dir)
	if err != nil {
		return err
	}
	defer unlock()

	files := map[memory.Target]*file{
		memory.TargetUser:    {path: filepath.Join(dir, UserFile), title: "# User", limit: s.opts.UserLimit},
		memory.TargetProject: {path: filepath.Join(dir, ProjectFile), title: "# Project memory", limit: s.opts.ProjectLimit},
	}
	for _, f := range files {
		if f.original, err = readFile(f.path); err != nil {
			return err
		}
		f.lines = splitLines(f.original)
	}
	date := s.opts.Now().Format("2006-01-02")
	for _, op := range ops {
		f, ok := files[op.Target]
		if !ok {
			return fmt.Errorf("%w: target must be %q or %q, not %q", memory.ErrRejected, memory.TargetUser, memory.TargetProject, op.Target)
		}
		if err := f.apply(op, date); err != nil {
			return err
		}
	}
	for target, f := range files {
		if err := f.checkLimit(target); err != nil {
			return err
		}
	}
	for _, f := range files {
		if content := f.content(); content != f.original {
			if err := writeAtomic(f.path, content); err != nil {
				return err
			}
		}
	}
	return nil
}

// file is one memory file being changed.
type file struct {
	path, title, original string
	limit                 int
	lines                 []string
}

func splitLines(content string) []string {
	content = strings.TrimRight(content, "\n")
	if content == "" {
		return nil
	}
	return strings.Split(content, "\n")
}

func (f *file) content() string {
	for len(f.lines) > 0 && strings.TrimSpace(f.lines[len(f.lines)-1]) == "" {
		f.lines = f.lines[:len(f.lines)-1]
	}
	if len(f.lines) == 0 {
		return ""
	}
	return strings.Join(f.lines, "\n") + "\n"
}

func (f *file) checkLimit(target memory.Target) error {
	size, before := utf8.RuneCountInString(f.content()), utf8.RuneCountInString(f.original)
	// A file someone made too long by hand can still shrink.
	if size <= f.limit || size <= before {
		return nil
	}
	return fmt.Errorf("%w: %s memory would be %d characters, over its limit of %d; remove entries that no longer matter or replace several with one shorter entry first", memory.ErrRejected, target, size, f.limit)
}

func (f *file) apply(op memory.Op, date string) error {
	switch op.Action {
	case memory.ActionAdd:
		entry, err := formatEntry(op.Text, date)
		if err != nil {
			return err
		}
		for _, e := range f.entries() {
			if normalize(e.text(f.lines)) == normalize(op.Text) {
				return fmt.Errorf("%w: %s memory already has this entry", memory.ErrRejected, op.Target)
			}
		}
		f.insert(entry, op.Section)
	case memory.ActionReplace, memory.ActionRemove:
		e, err := f.find(op)
		if err != nil {
			return err
		}
		var entry []string
		if op.Action == memory.ActionReplace {
			if entry, err = formatEntry(op.Text, date); err != nil {
				return err
			}
		}
		f.lines = slices.Concat(f.lines[:e.start], entry, f.lines[e.end:])
	default:
		return fmt.Errorf("%w: action must be add, replace or remove, not %q", memory.ErrRejected, op.Action)
	}
	return nil
}

// entry is a bullet and its continuation lines, f.lines[start:end].
type entry struct {
	start, end int
	section    string
}

func (e entry) text(lines []string) string { return strings.Join(lines[e.start:e.end], "\n") }

func (e entry) note(lines []string, target memory.Target) memory.Entry {
	note := memory.Entry{Text: e.text(lines)}
	if target == memory.TargetProject {
		note.Section = e.section
	}
	return note
}

func isBullet(line string) bool {
	return strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")
}

func (f *file) entries() []entry {
	var out []entry
	var section string
	for i := 0; i < len(f.lines); i++ {
		if heading, ok := strings.CutPrefix(f.lines[i], "## "); ok {
			section = strings.TrimSpace(heading)
		} else if strings.HasPrefix(f.lines[i], "# ") {
			section = ""
		}
		if !isBullet(f.lines[i]) {
			continue
		}
		end := i + 1
		for end < len(f.lines) && strings.TrimSpace(f.lines[end]) != "" && (f.lines[end][0] == ' ' || f.lines[end][0] == '\t') {
			end++
		}
		out = append(out, entry{start: i, end: end, section: section})
		i = end - 1
	}
	return out
}

func (f *file) find(op memory.Op) (entry, error) {
	match := strings.TrimSpace(op.Match)
	if match == "" {
		return entry{}, fmt.Errorf("%w: %s needs match: a piece of the entry's text", memory.ErrRejected, op.Action)
	}
	var found []entry
	entries := f.entries()
	for _, e := range entries {
		if strings.Contains(e.text(f.lines), match) {
			found = append(found, e)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return entry{}, fmt.Errorf("%w: no entry in %s memory contains %q%s", memory.ErrRejected, op.Target, match, f.matchHints(op.Target, f.closest(entries, match)))
	default:
		return entry{}, fmt.Errorf("%w: %d entries in %s memory contain %q; quote more of the one you mean%s", memory.ErrRejected, len(found), op.Target, match, f.matchHints(op.Target, found))
	}
}

// insert adds entry at the end of section, creating the section when it is
// missing, or at the end of the file without one.
func (f *file) insert(entry []string, section string) {
	if len(f.lines) == 0 {
		f.lines = []string{f.title, ""}
	}
	section = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(section), "#"))
	at := len(f.lines)
	if section != "" {
		heading := -1
		for i, line := range f.lines {
			if strings.HasPrefix(line, "## ") && strings.EqualFold(strings.TrimSpace(line[3:]), section) {
				heading = i
				break
			}
		}
		if heading < 0 {
			f.lines = append(trimBlank(f.lines), "", "## "+section, "")
			f.lines = append(f.lines, entry...)
			return
		}
		at = len(f.lines)
		for i := heading + 1; i < len(f.lines); i++ {
			if strings.HasPrefix(f.lines[i], "#") {
				at = i
				break
			}
		}
	}
	for at > 0 && strings.TrimSpace(f.lines[at-1]) == "" {
		at--
	}
	// Keep a blank line between a heading and the first entry under it.
	if at > 0 && strings.HasPrefix(f.lines[at-1], "#") {
		entry = append([]string{""}, entry...)
	}
	f.lines = slices.Concat(f.lines[:at], entry, f.lines[at:])
}

func trimBlank(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

var trailingDate = regexp.MustCompile(`\s*\(\d{4}-\d{2}-\d{2}\)$`)

// formatEntry turns text into bullet lines ending with date.
func formatEntry(text, date string) ([]string, error) {
	text = strings.TrimSpace(text)
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text, "- "), "* "))
	if text == "" {
		return nil, fmt.Errorf("%w: text must not be empty", memory.ErrRejected)
	}
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	last := len(lines) - 1
	lines[last] = trailingDate.ReplaceAllString(lines[last], "") + " (" + date + ")"
	for i := range lines {
		if i == 0 {
			lines[i] = "- " + lines[i]
		} else {
			lines[i] = "  " + lines[i]
		}
	}
	return lines, nil
}

// normalize reduces an entry to its words, so the same note written again
// with another date or wrapping is recognised.
func normalize(text string) string {
	text = trailingDate.ReplaceAllString(strings.TrimSpace(text), "")
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(text, "- "), "* "))
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

// lockDir takes an exclusive advisory lock on dir's lock file and returns
// the function that releases it.
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open memory lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("lock memory: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// writeAtomic replaces path with content in one rename, so a reader never
// sees half a file.
func writeAtomic(path, content string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("write memory: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write memory: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write memory: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write memory: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write memory: %w", err)
	}
	return nil
}
