// Package memory locates and loads the notes caretz keeps between sessions.
//
// A memory set is a folder with two Markdown files: user.md, how the user
// likes to work, and memory.md, facts about the project. Normal sessions keep
// one set per project under ~/.config/caretz/memory/projects/<key>, outside the
// workspace, so a cloned repository can't plant memory and sandboxed commands
// can't change it. With an explicit config root, as a bot host uses, the set
// lives in <config-root>/memory instead. Each peer bot has its own set in a
// peers/<name> folder below the project's.
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// UserFile holds how the user likes to work.
	UserFile = "user.md"
	// ProjectFile holds facts about the project.
	ProjectFile = "memory.md"
)

// Scope is where one runtime's memory sets live.
type Scope struct {
	// Root holds every memory set the runtime can reach. It is hidden from
	// the agent's file tools and sandboxed commands.
	Root string
	// Dir is the current project's memory set.
	Dir string
}

// Resolve returns the memory scope for a workspace. homeConfigDir is
// ~/.config/caretz; with an explicit config root, memory lives in that root
// instead and is not keyed by project, since the root already belongs to one
// deployment.
func Resolve(homeConfigDir, configRoot string, configRootSupplied bool, workspace string) Scope {
	if configRootSupplied {
		root := filepath.Join(configRoot, "memory")
		return Scope{Root: root, Dir: root}
	}
	root := filepath.Join(homeConfigDir, "memory")
	return Scope{Root: root, Dir: filepath.Join(root, "projects", ProjectKey(workspace))}
}

// PeerDir is the memory set of the peer bot called name. A name that would
// leave the peers folder is refused.
func (s Scope) PeerDir(name string) (string, error) {
	if !filepath.IsLocal(name) || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("invalid bot name %q", name)
	}
	return filepath.Join(s.Dir, "peers", name), nil
}

// ProjectKey names a workspace's project folder. Every worktree of a git
// repository, and every folder inside it, shares the key of the repository's
// main checkout; outside git the key comes from the workspace itself. The key
// is the readable path plus a short hash, so two paths that read the same
// once their separators are replaced still get different folders.
func ProjectKey(workspace string) string {
	root := projectRoot(workspace)
	sum := sha256.Sum256([]byte(root))
	var b strings.Builder
	for _, r := range root {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	name := strings.Trim(b.String(), "-.")
	if len(name) > 80 {
		name = name[len(name)-80:]
	}
	if name == "" {
		name = "root"
	}
	return name + "-" + hex.EncodeToString(sum[:4])
}

// projectRoot finds the folder that identifies workspace's project: the main
// checkout of the git repository that contains it, or workspace itself.
func projectRoot(workspace string) string {
	dir := filepath.Clean(workspace)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	for current := dir; ; {
		marker := filepath.Join(current, ".git")
		if info, err := os.Lstat(marker); err == nil {
			if info.IsDir() {
				return current
			}
			if info.Mode().IsRegular() {
				if main := linkedWorktreeMain(marker); main != "" {
					return main
				}
				return current
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return dir
		}
		current = parent
	}
}

// linkedWorktreeMain returns the main checkout of the linked worktree whose
// .git file is marker, or "" when marker isn't one. The repository must point
// back at marker, so a .git file a cloned repository ships can't claim
// another project's memory.
func linkedWorktreeMain(marker string) string {
	data, err := os.ReadFile(marker)
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(data))
	if !strings.HasPrefix(text, "gitdir:") {
		return ""
	}
	gitDir := strings.TrimSpace(strings.TrimPrefix(text, "gitdir:"))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(filepath.Dir(marker), gitDir)
	}
	gitDir, err = filepath.EvalSymlinks(filepath.Clean(gitDir))
	if err != nil {
		return ""
	}
	back, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
	if err != nil || !samePath(strings.TrimSpace(string(back)), marker) {
		return ""
	}
	common, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return ""
	}
	commonDir := strings.TrimSpace(string(common))
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	commonDir, err = filepath.EvalSymlinks(filepath.Clean(commonDir))
	if err != nil {
		return ""
	}
	if filepath.Base(commonDir) == ".git" {
		return filepath.Dir(commonDir)
	}
	return commonDir
}

func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// Snapshot is a memory set as it was read.
type Snapshot struct {
	User    string
	Project string
}

// Load reads the memory set in dir. Missing files are empty.
func Load(dir string) (Snapshot, error) {
	user, err := readOptional(filepath.Join(dir, UserFile))
	if err != nil {
		return Snapshot{}, err
	}
	project, err := readOptional(filepath.Join(dir, ProjectFile))
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{User: user, Project: project}, nil
}

func readOptional(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read memory %s: %w", path, err)
	}
	return strings.TrimSpace(string(data)), nil
}

// Empty reports whether neither file has content.
func (s Snapshot) Empty() bool { return s.User == "" && s.Project == "" }

// promptGuidance never changes, so the system prompt stays cacheable.
const promptGuidance = `Memory from earlier sessions:
- These notes were kept in earlier sessions. user_memory is how the user likes to work; project_memory is about the project.
- An entry can be out of date. Check it against the code before relying on it, and when it conflicts with what the user says now, follow the user.`

// Prompt renders the snapshot for the system prompt; "" when it is empty.
func (s Snapshot) Prompt() string {
	if s.Empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString(promptGuidance)
	if s.User != "" {
		b.WriteString("\n\n<user_memory>\n")
		b.WriteString(s.User)
		b.WriteString("\n</user_memory>")
	}
	if s.Project != "" {
		b.WriteString("\n\n<project_memory>\n")
		b.WriteString(s.Project)
		b.WriteString("\n</project_memory>")
	}
	return b.String()
}
