package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TrustStore records which workspace hooks and allow rules the user trusted,
// by a hash of their content (see TrustHash). A change to them, by anyone,
// including the model, needs new trust.
type TrustStore struct {
	Path string
}

type trustFile struct {
	Workspaces map[string]trustEntry `json:"workspaces"`
}

type trustEntry struct {
	Hash      string    `json:"hash"`
	TrustedAt time.Time `json:"trustedAt"`
}

// TrustStorePath returns trust.json next to the home config file.
func TrustStorePath(homeConfigPath string) string {
	return filepath.Join(filepath.Dir(homeConfigPath), "trust.json")
}

// Trusted reports whether hash is the trusted state of workspace. An empty
// hash means the workspace has nothing that needs trust.
func (s TrustStore) Trusted(workspace, hash string) (bool, error) {
	if hash == "" {
		return true, nil
	}
	file, err := s.read()
	if err != nil {
		return false, err
	}
	entry, ok := file.Workspaces[canonicalWorkspace(workspace)]
	return ok && entry.Hash == hash, nil
}

// Trust records hash as the trusted state of workspace.
func (s TrustStore) Trust(workspace, hash string) error {
	if hash == "" {
		return nil
	}
	file, err := s.read()
	if err != nil {
		return err
	}
	if file.Workspaces == nil {
		file.Workspaces = map[string]trustEntry{}
	}
	file.Workspaces[canonicalWorkspace(workspace)] = trustEntry{Hash: hash, TrustedAt: time.Now().UTC()}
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

func canonicalWorkspace(workspace string) string {
	if resolved, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = resolved
	}
	if abs, err := filepath.Abs(workspace); err == nil {
		return abs
	}
	return workspace
}
