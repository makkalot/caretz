package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/internal/output"
	"github.com/makkalot/caretz/internal/subagents"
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

// agentHookSources returns a source for each agent file in dirs whose
// frontmatter has hooks. Files in workspaceDir come with the repository, so
// they count as workspace settings for trust; the other directories are the
// user's own. Files that don't parse are skipped here: agent discovery
// reports them.
func agentHookSources(dirs []string, workspaceDir string) []hooks.Source {
	var sources []hooks.Source
	for _, dir := range dirs {
		scope := hooks.ScopeConfigRoot
		if filepath.Clean(dir) == filepath.Clean(workspaceDir) {
			scope = hooks.ScopeWorkspace
		}
		defs, _ := subagents.DiscoverFromDir(dir)
		for _, def := range defs {
			if len(def.Hooks) == 0 {
				continue
			}
			sources = append(sources, hooks.Source{Path: def.Path, Scope: scope, Profile: "agent " + def.Name, Hooks: def.Hooks})
		}
	}
	return sources
}

// resolveHooks collects hooks and permissions from caretz profiles and, when
// claudeCompat.settings is on, Claude Code's settings files. Workspace hooks
// and allow rules apply only once trusted: trustFlag trusts their current
// content and records it, so later runs trust it until it changes. Without the
// flag, confirm asks the user instead; it is nil when nobody can answer.
// version is the caretz version hooks see in their input.
func resolveHooks(fileConfig config.Config, cwd, homeConfigPath string, agentsDirs []string, version string, trustFlag bool, confirm trustConfirm, stderr io.Writer) (hookSetup, error) {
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
	// An untrusted project's agents don't load, but their hooks still count
	// here, so trusting the project trusts what is there now.
	agentSources := agentHookSources(protectedAgentDirs(cwd, agentsDirs), subagents.AgentsDir(cwd))
	if len(sources) == 0 && len(agentSources) == 0 {
		return setup, nil
	}
	hash := hooks.TrustHash(cwd, append(slices.Clone(sources), agentSources...))
	store := trustStore(homeConfigPath)
	trusted, err := store.Trusted(cwd, hash)
	if err != nil {
		return setup, err
	}
	accepted := trustFlag
	if !trusted && !trustFlag && confirm != nil {
		untrusted := hooks.Build(sources, false).Untrusted
		for _, source := range agentSources {
			if source.Scope.InWorkspace() {
				untrusted = append(untrusted, source.Path+": hooks")
			}
		}
		// Some settings, such as additionalDirectories, count for the hash
		// but never apply, so there may be nothing to ask about.
		if len(untrusted) > 0 {
			if accepted, err = confirm(hooksTrustQuestion(cwd, untrusted)); err != nil {
				return setup, err
			}
		}
	}
	if !trusted && accepted {
		if err := store.Trust(cwd, hash); err != nil {
			return setup, err
		}
		trusted = true
		if trustFlag {
			output.Warnf(stderr, "trusted this workspace's hooks and allow rules as they are now; a change to them needs --trust-workspace again")
		}
	}
	setup.policy = hooks.Build(sources, trusted)
	setup.policy.Version = version
	for _, warning := range setup.policy.Warnings {
		output.Warnf(stderr, "%s", warning)
	}
	var untrustedAgents []string
	for _, source := range agentSources {
		if source.Scope.InWorkspace() && !trusted {
			untrustedAgents = append(untrustedAgents, source.Path)
			continue
		}
		setup.policy.TrustAgentHooks(source.Path, source.Hooks)
	}
	if len(untrustedAgents) > 0 {
		output.Warnf(stderr, "hooks in workspace agents are not trusted, ignored: %s; run once with --trust-workspace to trust them", strings.Join(untrustedAgents, ", "))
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
