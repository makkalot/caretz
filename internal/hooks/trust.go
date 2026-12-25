package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// TrustStore records what the user trusted in each project. A project's files
// (such as AGENTS.md, skills, and agents) are trusted once, except that each
// link leading outside the project is trusted with its target. Its hooks and
// allow rules are trusted by a hash of their content (see TrustHash), so a
// change to them, by anyone, including the model, needs new trust.
type TrustStore struct {
	Path string
	// Project maps a workspace to the folder that identifies its project, so
	// worktrees and subfolders share one entry. Nil keeps each workspace
	// apart.
	Project func(workspace string) string
}

type trustFile struct {
	Workspaces map[string]trustEntry `json:"workspaces"`
}

type trustEntry struct {
	// Folder is set once the user trusted the project's files.
	Folder bool `json:"folder,omitempty"`
	// Links are the links leading outside the project the user trusted, each
	// with its target.
	Links []string `json:"links,omitempty"`
	// Hashes are the hooks and allow rules the user trusted. Worktrees can
	// have different ones checked out, so all of them stay trusted.
	Hashes    []string  `json:"hashes,omitempty"`
	TrustedAt time.Time `json:"trustedAt"`
}

// TrustStorePath returns trust.json next to the home config file.
func TrustStorePath(homeConfigPath string) string {
	return filepath.Join(filepath.Dir(homeConfigPath), "trust.json")
}

// Trusted reports whether the user trusted hash in workspace's project. An
// empty hash means the workspace has nothing that needs trust.
func (s TrustStore) Trusted(workspace, hash string) (bool, error) {
	if hash == "" {
		return true, nil
	}
	file, err := s.read()
	if err != nil {
		return false, err
	}
	return slices.Contains(file.Workspaces[s.key(workspace)].Hashes, hash), nil
}

// FolderTrusted reports whether the user trusted the files of workspace's
// project.
func (s TrustStore) FolderTrusted(workspace string) (bool, error) {
	file, err := s.read()
	if err != nil {
		return false, err
	}
	return file.Workspaces[s.key(workspace)].Folder, nil
}

// Trust records that the user trusts hash in workspace's project.
func (s TrustStore) Trust(workspace, hash string) error {
	if hash == "" {
		return nil
	}
	return s.update(workspace, func(entry *trustEntry) {
		if !slices.Contains(entry.Hashes, hash) {
			entry.Hashes = append(entry.Hashes, hash)
		}
	})
}

// TrustedLinks returns the links of workspace's project the user trusted.
func (s TrustStore) TrustedLinks(workspace string) ([]string, error) {
	file, err := s.read()
	if err != nil {
		return nil, err
	}
	return file.Workspaces[s.key(workspace)].Links, nil
}

// TrustFolder records that the user trusts the files of workspace's project,
// and links, the ones among them that lead outside it. It doesn't trust its
// hooks or allow rules; use Trust for those.
func (s TrustStore) TrustFolder(workspace string, links ...string) error {
	return s.update(workspace, func(entry *trustEntry) {
		entry.Folder = true
		for _, link := range links {
			if !slices.Contains(entry.Links, link) {
				entry.Links = append(entry.Links, link)
			}
		}
	})
}

func (s TrustStore) update(workspace string, change func(*trustEntry)) error {
	file, err := s.read()
	if err != nil {
		return err
	}
	if file.Workspaces == nil {
		file.Workspaces = map[string]trustEntry{}
	}
	key := s.key(workspace)
	entry := file.Workspaces[key]
	change(&entry)
	entry.TrustedAt = time.Now().UTC()
	file.Workspaces[key] = entry
	data, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return fmt.Errorf("create trust store directory: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.Path), ".trust-*.json")
	if err != nil {
		return fmt.Errorf("write trust store: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write trust store: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write trust store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write trust store: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.Path); err != nil {
		return fmt.Errorf("write trust store: %w", err)
	}
	return nil
}

func (s TrustStore) read() (trustFile, error) {
	var file trustFile
	data, err := os.ReadFile(s.Path)
	if os.IsNotExist(err) {
		return file, nil
	}
	if err != nil {
		return file, fmt.Errorf("read trust store %s: %w", s.Path, err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return file, fmt.Errorf("parse trust store %s: %w", s.Path, err)
	}
	return file, nil
}

// key names workspace's entry in the trust file.
func (s TrustStore) key(workspace string) string {
	if s.Project != nil {
		workspace = s.Project(workspace)
	}
	if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = resolved
	}
	if abs, err := filepath.Abs(workspace); err == nil {
		return abs
	}
	return workspace
}
