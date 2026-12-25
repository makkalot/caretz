package agent

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/makkalot/caretz/internal/safefile"
	"github.com/makkalot/caretz/internal/sandbox"
	"github.com/makkalot/caretz/internal/tools"
	"github.com/makkalot/caretz/lib/llm"
	"golang.org/x/sys/unix"
)

const (
	maxToolOutputFile    = 10 * 1024 * 1024
	maxSessionToolOutput = 50 * 1024 * 1024
	toolOutputRetention  = 7 * 24 * time.Hour
	toolOutputLockWait   = 2 * time.Second
)

var errToolOutputLocked = errors.New("tool output storage is locked by another process")

var safeOutputName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,160}$`)
var savedOutputName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,160}-[0-9a-f]{64}\.[a-z0-9]{1,8}$`)

type toolOutputStore struct {
	workspace string
	session   string
	incognito bool
}

func outputPathComponent(name string) string {
	if safeOutputName.MatchString(name) {
		return name
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
}

func (a *AgentLoop) previewToolOutput(call llm.ToolCall, content string) (string, string) {
	limit := a.ToolRegistry().ResultOutputLimit(call)
	if limit == -1 || len(content) <= limit {
		return content, ""
	}

	path, saveNotice := "", "Full output was not saved."
	if a.toolOutput.incognito {
		saveNotice = "Full output was not saved in incognito mode."
	} else if saved, err := a.toolOutput.save(call.Name, content); err != nil {
		a.logger.Warn("Failed to save the full output of tool %s: %v", call.Name, err)
	} else {
		path = saved
		saveNotice = "Full output: " + path + "\nSearch it with Grep, or page through it with Read and offset/limit."
		if len(content) > maxToolOutputFile {
			saveNotice += "\nThe saved file is incomplete (10 MiB file limit)."
		}
		// Producers put a notice at the start of a line. Text that quotes one,
		// such as source code, rarely does.
		hasNotice := func(notice string) bool { return strings.Contains(content, "\n"+notice) }
		if hasNotice(sandbox.OutputLimitNotice) {
			saveNotice += "\nThe saved file is incomplete (sandbox 1 MiB capture limit)."
		}
		if hasNotice(tools.HTTPOutputLimitNotice) {
			saveNotice += "\nThe saved file is incomplete (HTTP 1 MiB capture limit)."
		}
		if hasNotice(tools.CommandInterruptedNotice) {
			saveNotice += "\nThe command was interrupted and the saved output may be incomplete."
		}
	}
	return formatToolPreview(content, saveNotice, limit), path
}

func formatToolPreview(content, saveNotice string, limit int) string {
	lines := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		lines++
	}
	note := fmt.Sprintf("[Output too long: %d bytes, %d lines. The middle is not shown.\n%s]", len(content), lines, saveNotice)
	// A tiny requested preview still needs room for its notice and path.
	budget := max(0, min(limit, tools.MaxToolOutputBytes)-len(note)-4)
	if budget == 0 {
		return note
	}
	content = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			return '�'
		}
		return r
	}, content)
	left := budget / 2
	right := len(content) - (budget - left)
	for left > 0 && !utf8.RuneStart(content[left]) {
		left--
	}
	for right < len(content) && !utf8.RuneStart(content[right]) {
		right++
	}
	if newline := strings.LastIndexByte(content[:left], '\n'); newline >= left/2 {
		left = newline
	}
	if newline := strings.IndexByte(content[right:], '\n'); newline >= 0 && newline < (len(content)-right)/2 {
		right += newline + 1
	}
	return strings.TrimRight(content[:left], "\n") + "\n\n" + note + "\n\n" + strings.TrimLeft(content[right:], "\n")
}

// openOutputDir opens a single component relative to an already opened
// directory. Keeping the handles open prevents a path swap from redirecting
// creation or cleanup through a symlink.
func openOutputDir(parent *os.File, name string, create bool) (*os.File, error) {
	dir, err := safefile.OpenDirAt(parent, name, create, 0o700)
	if err != nil {
		return nil, fmt.Errorf("open tool output folder %s: %w", filepath.Join(parent.Name(), name), err)
	}
	return dir, nil
}

// lockOutputRoot never waits longer than wait. Sandboxed commands can read the
// directory, which is enough to hold its lock for as long as they like.
func lockOutputRoot(root *os.File, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(root.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(err, unix.EWOULDBLOCK) {
			return err
		}
		if !time.Now().Before(deadline) {
			return errToolOutputLocked
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// openRoot returns the locked storage directory, waiting up to lockWait for
// other sessions to finish with it.
func (s toolOutputStore) openRoot(lockWait time.Duration) (root *os.File, err error) {
	if s.incognito || s.workspace == "" {
		return nil, errors.New("tool output storage is disabled")
	}
	absWorkspace, err := filepath.Abs(s.workspace)
	if err != nil {
		return nil, err
	}
	// Ancestors of the workspace can be aliases, such as /var on macOS.
	// Open the workspace and every component below it without following links.
	parent, err := filepath.EvalSymlinks(filepath.Dir(absWorkspace))
	if err != nil {
		return nil, err
	}
	workspacePath := filepath.Join(parent, filepath.Base(absWorkspace))
	// The sandbox protects this same folder from commands.
	rel, err := filepath.Rel(workspacePath, sandbox.ToolOutputDir(workspacePath))
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(workspacePath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open workspace %s: %w", workspacePath, err)
	}
	root = os.NewFile(uintptr(fd), workspacePath)
	defer func() {
		if err != nil && root != nil {
			err = errors.Join(err, root.Close())
			root = nil
		}
	}()
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		dir, err := openOutputDir(root, name, true)
		if err != nil {
			return root, err
		}
		if err := root.Close(); err != nil {
			root = dir
			return root, err
		}
		root = dir
	}
	if err := lockOutputRoot(root, lockWait); err != nil {
		return root, err
	}
	err = root.Chmod(0o700)
	if err == nil {
		err = writeOutputFile(root, ".gitignore", "*\n")
	}
	return root, err
}

// Publish a complete file exclusively. A pre-existing name is reusable only
// if it already holds the same bytes and has the expected private permissions.
func writeOutputFile(dir *os.File, name, content string) (err error) {
	fd := int(dir.Fd())
	existing, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err == nil {
		file := os.NewFile(uintptr(existing), name)
		defer func() { err = errors.Join(err, file.Close()) }()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() != int64(len(content)) {
			return errors.New("unexpected existing tool output file")
		}
		data, err := io.ReadAll(io.LimitReader(file, int64(len(content))+1))
		if err != nil {
			return err
		}
		if string(data) != content {
			return errors.New("existing tool output file has different content")
		}
		return nil
	}
	if !errors.Is(err, unix.ENOENT) {
		return err
	}
	tmp := ".output-" + rand.Text()
	output, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unix.Unlinkat(fd, tmp, 0)) }()
	file := os.NewFile(uintptr(output), tmp)
	if err := file.Chmod(0o600); err != nil {
		return errors.Join(err, file.Close())
	}
	_, writeErr := file.WriteString(content)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return unix.Linkat(fd, tmp, fd, name, 0)
}

// save keeps a text result, cut to the file limit.
func (s toolOutputStore) save(tool, content string) (string, error) {
	return s.write(outputFileName(tool, ".txt", content), content[:min(len(content), maxToolOutputFile)])
}

// saveFile keeps a file a tool downloaded, whole. The tool limits its size.
func (s toolOutputStore) saveFile(tool, ext string, data []byte) (string, error) {
	content := string(data)
	return s.write(outputFileName(tool, ext, content), content)
}

func outputFileName(tool, ext, content string) string {
	return fmt.Sprintf("%s-%x%s", outputPathComponent(tool), sha256.Sum256([]byte(content)), ext)
}

func (s toolOutputStore) write(name, content string) (_ string, err error) {
	root, err := s.openRoot(toolOutputLockWait)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	dir, err := openOutputDir(root, outputPathComponent(s.session), true)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	if err := dir.Chmod(0o700); err != nil {
		return "", fmt.Errorf("restrict tool output folder %s: %w", dir.Name(), err)
	}
	if err := writeOutputFile(dir, name, content); err != nil {
		return "", fmt.Errorf("write tool output %s: %w", filepath.Join(dir.Name(), name), err)
	}
	if err := pruneOutputFiles(dir, time.Time{}, name); err != nil {
		return "", fmt.Errorf("remove old tool output in %s: %w", dir.Name(), err)
	}
	return filepath.Join(dir.Name(), name), nil
}

func (s toolOutputStore) initialize(now time.Time) (err error) {
	if s.incognito {
		return nil
	}
	root, err := s.openRoot(0)
	if errors.Is(err, errToolOutputLocked) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	entries, err := root.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range entries {
		if !safeOutputName.MatchString(name) {
			continue
		}
		dir, openErr := openOutputDir(root, name, false)
		if openErr != nil {
			continue
		}
		err = errors.Join(err, pruneOutputFiles(dir, now.Add(-toolOutputRetention), ""), dir.Close())
		removeErr := unix.Unlinkat(int(root.Fd()), name, unix.AT_REMOVEDIR)
		if removeErr != nil && !errors.Is(removeErr, unix.ENOTEMPTY) && !errors.Is(removeErr, unix.EEXIST) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

func pruneOutputFiles(dir *os.File, before time.Time, keep string) error {
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return err
	}
	type outputFile struct {
		name     string
		size     int64
		modified time.Time
	}
	var files []outputFile
	var total int64
	fd := int(dir.Fd())
	for _, name := range names {
		if !savedOutputName.MatchString(name) && !strings.HasPrefix(name, ".output-") {
			continue
		}
		var stat unix.Stat_t
		if err := unix.Fstatat(fd, name, &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFREG {
			continue
		}
		modified := time.Unix(stat.Mtim.Unix())
		total += stat.Size
		if name != keep {
			files = append(files, outputFile{name, stat.Size, modified})
		}
	}
	slices.SortFunc(files, func(a, b outputFile) int {
		if order := a.modified.Compare(b.modified); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	for _, file := range files {
		if total <= maxSessionToolOutput && !file.modified.Before(before) {
			break
		}
		if err := unix.Unlinkat(fd, file.name, 0); err != nil {
			return err
		}
		total -= file.size
	}
	return nil
}
