package app

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/output"
)

// hookSetup is the hooks and permission rules a run uses, and the sandbox
// paths they add: path deny rules, and the settings files the session must
// not edit, so the model can't change its own hooks.
type hookSetup struct {
	policy        *hooks.Policy
	hiddenPaths   []string
	readOnlyPaths []string
}

// withDeniedTools adds the tools bare deny rules such as "Bash" remove, so
// the model isn't offered them at all.
func withDeniedTools(disabled map[string]bool, policy *hooks.Policy) map[string]bool {
	for _, name := range policy.DisabledTools() {
		if disabled == nil {
			disabled = map[string]bool{}
		}
		disabled[name] = true
	}
	return disabled
}

// resolveHooks collects hooks and permissions from caretz profiles and, when
// claudeCompat.settings is on, Claude Code's settings files. Workspace hooks
// and allow rules apply only once trusted: trustFlag trusts their current
// content and records it, so later runs trust it until it changes. version
// is the caretz version hooks see in their input.
func resolveHooks(fileConfig config.Config, cwd, homeConfigPath, version string, trustFlag bool, stderr io.Writer) (hookSetup, error) {
	var sources []hooks.Source
	for _, source := range fileConfig.PolicySources {
		scope := hooks.ScopeWorkspace
		switch {
		case source.Path == homeConfigPath:
			scope = hooks.ScopeHome
		case source.Trusted:
			scope = hooks.ScopeConfigRoot
		}
		sources = append(sources, hooks.Source{
			Path: source.Path, Scope: scope, Profile: source.Profile, Anchor: cwd,
			Hooks: source.Hooks, Permissions: source.Permissions, DisableAllHooks: source.DisableAllHooks,
		})
	}
	var setup hookSetup
	if fileConfig.ClaudeSettingsEnabled() {
		home, err := os.UserHomeDir()
		if err != nil {
			return setup, fmt.Errorf("find home directory for Claude settings: %w", err)
		}
		claudeSources, err := hooks.ClaudeSources(home, cwd)
		if err != nil {
			return setup, err
		}
		sources = append(sources, claudeSources...)
		for _, file := range hooks.ClaudeSettingsPaths(home, cwd) {
			if !file.Scope.InWorkspace() {
				continue
			}
			if _, err := os.Stat(file.Path); err == nil {
				setup.readOnlyPaths = append(setup.readOnlyPaths, file.Path)
			}
		}
	}
	if len(sources) == 0 {
		return setup, nil
	}
	hash := hooks.TrustHash(sources)
	store := hooks.TrustStore{Path: hooks.TrustStorePath(homeConfigPath)}
	trusted, err := store.Trusted(cwd, hash)
	if err != nil {
		return setup, err
	}
	if !trusted && trustFlag {
		if err := store.Trust(cwd, hash); err != nil {
			return setup, err
		}
		trusted = true
		output.Warnf(stderr, "trusted this workspace's hooks and allow rules as they are now; a change to them needs --trust-workspace-hooks again")
	}
	setup.policy = hooks.Build(sources, trusted)
	setup.policy.Version = version
	for _, warning := range setup.policy.Warnings {
		output.Warnf(stderr, "%s", warning)
	}
	// Without a home directory, ~/ rules stay unmapped and only stop the file
	// tools.
	home, _ := os.UserHomeDir()
	hidden, readOnly, unmapped := setup.policy.SandboxPaths(cwd, home)
	setup.hiddenPaths = hidden
	setup.readOnlyPaths = append(setup.readOnlyPaths, readOnly...)
	if len(unmapped) > 0 {
		output.Warnf(stderr, "permissions.deny %s only stop the file tools, not Bash: the sandbox can only hide or protect a path such as ./.env or ./secrets/**, not a pattern or a bare name", strings.Join(unmapped, ", "))
	}
	return setup, nil
}
