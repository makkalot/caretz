package tools

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/makkalot/caretz/internal/safefile"
)

const (
	// readHintMaxSuggestions caps the similar paths a missing-file error lists.
	readHintMaxSuggestions = 5
	// readHintMaxEntries and readHintMaxDuration bound the workspace walk.
	readHintMaxEntries  = 20000
	readHintMaxDuration = 250 * time.Millisecond
)

// readHintSkipDirs are directories never searched for similar paths.
var readHintSkipDirs = map[string]bool{
	".git": true, ".hg": true, ".svn": true, "node_modules": true,
}

// readFileError turns a failed read of filePath (requested as requested)
// into an error the model can act on: a missing file lists similar paths in
// the workspace, a directory points at Ls.
func (r *Registry) readFileError(err error, requested, filePath, workspace string) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		msg := fmt.Sprintf("file not found: %s", requested)
		if suggestions := r.similarPaths(filePath, workspace); len(suggestions) > 0 {
			msg += "\ndid you mean:\n  " + strings.Join(suggestions, "\n  ")
		}
		return errors.New(msg)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("permission denied reading %s", requested)
	case errors.Is(err, syscall.EISDIR):
		return fmt.Errorf("%s is a directory; use Ls to list it or Find to search it", requested)
	}
	return fmt.Errorf("reading %s: %w", requested, err)
}

type pathSuggestion struct {
	rel      string
	sameName bool
	distance int
}

// similarPaths walks the workspace, within a time and entry budget, for
// files with the same name as filePath in other folders, then files whose
// name is a close spelling of it. Paths are returned relative to workspace.
func (r *Registry) similarPaths(filePath, workspace string) []string {
	if workspace == "" {
		return nil
	}
	target := strings.ToLower(filepath.Base(filePath))
	if target == "" || target == "." || target == string(filepath.Separator) {
		return nil
	}
	targetRel := strings.ToLower(filePath)
	if rel, err := filepath.Rel(workspace, filePath); err == nil {
		targetRel = strings.ToLower(rel)
	}
	maxTypos := maxNameTypos(len(target))
	deadline := time.Now().Add(readHintMaxDuration)
	entries := 0
	var found []pathSuggestion
	_ = safefile.WalkDir(workspace, func(path string, d fs.DirEntry, err error) error {
		entries++
		if entries > readHintMaxEntries || (entries%256 == 0 && time.Now().After(deadline)) {
			return filepath.SkipAll
		}
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if path != workspace && (readHintSkipDirs[d.Name()] || r.isHiddenPath(path)) {
				return filepath.SkipDir
			}
			return nil
		}
		name := strings.ToLower(d.Name())
		rel, relErr := filepath.Rel(workspace, path)
		if relErr != nil {
			return nil
		}
		if name == target {
			if !r.isHiddenPath(path) {
				found = append(found, pathSuggestion{rel: rel, sameName: true, distance: levenshtein(targetRel, strings.ToLower(rel))})
			}
			return nil
		}
		if abs(len(name)-len(target)) > maxTypos {
			return nil
		}
		if dist := levenshtein(target, name); dist <= maxTypos && !r.isHiddenPath(path) {
			found = append(found, pathSuggestion{rel: rel, distance: dist})
		}
		return nil
	})
	sort.SliceStable(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.sameName != b.sameName {
			return a.sameName
		}
		if a.distance != b.distance {
			return a.distance < b.distance
		}
		return a.rel < b.rel
	})
	if len(found) > readHintMaxSuggestions {
		found = found[:readHintMaxSuggestions]
	}
	paths := make([]string, len(found))
	for i, s := range found {
		paths[i] = s.rel
	}
	return paths
}

// maxNameTypos is how many edits a file name may be from the requested one
// and still count as a close spelling.
func maxNameTypos(n int) int {
	switch {
	case n <= 4:
		return 1
	case n <= 10:
		return 2
	default:
		return 3
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// levenshtein is the edit distance between a and b, by byte.
func levenshtein(a, b string) int {
	if len(a) < len(b) {
		a, b = b, a
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cur := row[j]
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			row[j] = min(row[j]+1, row[j-1]+1, prev+cost)
			prev = cur
		}
	}
	return row[len(b)]
}
