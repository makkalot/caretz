package hooks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// ClaudeUserDir returns Claude Code's user settings directory: $CLAUDE_CONFIG_DIR
// or ~/.claude.
func ClaudeUserDir(home string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".claude")
}

// ClaudeSettingsPaths lists the Claude Code settings files caretz reads, in
// merge order, with their scopes.
func ClaudeSettingsPaths(home, workspace string) []struct {
	Path  string
	Scope Scope
} {
	return []struct {
		Path  string
		Scope Scope
	}{
		{filepath.Join(ClaudeUserDir(home), "settings.json"), ScopeClaudeUser},
		{filepath.Join(workspace, ".claude", "settings.json"), ScopeClaudeProject},
		{filepath.Join(workspace, ".claude", "settings.local.json"), ScopeClaudeLocal},
	}
}

// ClaudeSources reads the hooks and permissions blocks of Claude Code's
// settings files. Missing files are skipped; other keys are ignored.
func ClaudeSources(home, workspace string) ([]Source, error) {
	var sources []Source
	for _, file := range ClaudeSettingsPaths(home, workspace) {
		data, err := os.ReadFile(file.Path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read Claude settings %s: %w", file.Path, err)
		}
		var raw struct {
			Hooks           json.RawMessage `json:"hooks"`
			Permissions     json.RawMessage `json:"permissions"`
			DisableAllHooks *bool           `json:"disableAllHooks"`
			Sandbox         json.RawMessage `json:"sandbox"`
		}
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, fmt.Errorf("parse Claude settings %s: %w", file.Path, err)
		}
		anchor := workspace
		if file.Scope == ScopeClaudeUser {
			anchor = ClaudeUserDir(home)
		}
		sources = append(sources, Source{
			Path: file.Path, Scope: file.Scope, Anchor: anchor,
			Hooks: raw.Hooks, Permissions: raw.Permissions, DisableAllHooks: raw.DisableAllHooks,
			IgnoredSandbox: hasContent(raw.Sandbox),
		})
	}
	return sources, nil
}
