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
	// config is the config to run with: with the workspace's settings if the
	// user trusts them as they are now, and without them otherwise.
	config config.Config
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

// configHookSources turns the hooks and permissions blocks of caretz configs
// into hook sources.
func configHookSources(policies []config.PolicySource, cwd, homeConfigPath string) []hooks.Source {
	var sources []hooks.Source
	for _, source := range policies {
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
	return sources
}

// workspaceSettings are the settings files besides the caretz configs, and
// everything in the workspace that needs trust by its content.
type workspaceSettings struct {
	claude []hooks.Source
	agents []hooks.Source
	// project is the workspace caretz config: its settings, and its hooks and
	// permissions in every profile.
	project       []hooks.Source
	readOnlyPaths []string
}

func (s workspaceSettings) hash(cwd string) string {
	return hooks.TrustHash(cwd, slices.Concat(s.project, s.claude, s.agents))
}

// widenings describes what trusting the settings allows.
func (s workspaceSettings) widenings() []string {
	asked := slices.Concat(s.project, s.claude)
	for _, source := range s.agents {
		source.Profile = "" // the file's path already names the agent
		asked = append(asked, source)
	}
	return hooks.DescribeWidenings(asked)
}

// collectWorkspaceSettings reads the settings files that fileConfig doesn't
// hold: Claude Code's, when claudeCompat.settings is on, and agent files.
func collectWorkspaceSettings(fileConfig config.Config, cwd, homeConfigPath string, agentsDirs []string) (workspaceSettings, error) {
	settings := workspaceSettings{project: configHookSources(fileConfig.ProjectPolicies, cwd, homeConfigPath)}
	if len(fileConfig.ProjectSettings) > 0 {
		settings.project = append(settings.project, hooks.Source{
			Path: config.ProjectPath(cwd), Scope: hooks.ScopeWorkspace, Settings: fileConfig.ProjectSettings,
		})
	}
	if fileConfig.ClaudeSettingsEnabled() {
		home, err := os.UserHomeDir()
		if err != nil {
			return settings, fmt.Errorf("find home directory for Claude settings: %w", err)
		}
		if settings.claude, err = hooks.ClaudeSources(home, cwd); err != nil {
			return settings, err
		}
		for _, file := range hooks.ClaudeSettingsPaths(home, cwd) {
			if !file.Scope.InWorkspace() {
				continue
			}
			if _, err := os.Stat(file.Path); err == nil {
				settings.readOnlyPaths = append(settings.readOnlyPaths, file.Path)
			}
		}
	}
	// An untrusted project's agents don't load, but their hooks still count
	// here, so trusting the project trusts what is there now.
	settings.agents = agentHookSources(protectedAgentDirs(cwd, agentsDirs), subagents.AgentsDir(cwd))
	return settings, nil
}

// storedSettingsTrust reports whether the user trusted the workspace settings
// as they are now. It asks nothing and records nothing, so code that runs
// before the trust question can use it.
func storedSettingsTrust(settings workspaceSettings, cwd, homeConfigPath string) (bool, error) {
	return trustStore(homeConfigPath).Trusted(cwd, settings.hash(cwd))
}

// decideSettingsTrust reports whether the workspace settings apply. trustFlag
// trusts their current content and records it, so later runs trust it until it
// changes. Without the flag, confirm asks the user instead; it is nil when
// nobody can answer.
func decideSettingsTrust(settings workspaceSettings, cwd, homeConfigPath string, trustFlag bool, confirm trustConfirm, stderr io.Writer) (bool, error) {
	trusted, err := storedSettingsTrust(settings, cwd, homeConfigPath)
	if err != nil || trusted {
		return trusted, err
	}
	accepted := trustFlag
	if !trustFlag && confirm != nil {
		// Some settings, such as disableAllHooks: false, count for the hash
		// but change nothing, so there may be nothing to ask about.
		if widenings := settings.widenings(); len(widenings) > 0 {
			if accepted, err = confirm(settingsTrustQuestion(cwd, widenings)); err != nil {
				return false, err
			}
		}
	}
	if !accepted {
		return false, nil
	}
	if err := trustStore(homeConfigPath).Trust(cwd, settings.hash(cwd)); err != nil {
		return false, err
	}
	if trustFlag {
		output.Warnf(stderr, "trusted this workspace's config, hooks and allow rules as they are now; a change to them needs --trust-workspace again")
	}
	return true, nil
}

// resolveHooks collects hooks and permissions from caretz profiles and, when
// claudeCompat.settings is on, Claude Code's settings files. The workspace's
// config, hooks and allow rules apply only once trusted (see
// decideSettingsTrust); its deny and ask rules always do.
// version is the caretz version hooks see in their input.
func resolveHooks(fileConfig config.Config, cwd, homeConfigPath string, agentsDirs []string, version string, trustFlag bool, confirm trustConfirm, stderr io.Writer) (hookSetup, error) {
	settings, err := collectWorkspaceSettings(fileConfig, cwd, homeConfigPath, agentsDirs)
	if err != nil {
		return hookSetup{}, err
	}
	trusted, err := decideSettingsTrust(settings, cwd, homeConfigPath, trustFlag, confirm, stderr)
	if err != nil {
		return hookSetup{}, err
	}
	setup := hookSetup{readOnlyPaths: settings.readOnlyPaths}
	if setup.config, err = fileConfig.ApplyTrust(trusted); err != nil {
		return hookSetup{}, err
	}
	sources := append(configHookSources(setup.config.PolicySources, cwd, homeConfigPath), settings.claude...)
	if !trusted {
		// Named only for the warning about what is left out.
		for _, source := range settings.project {
			if len(source.Settings) > 0 {
				sources = append(sources, source)
			}
		}
	}
	if len(sources) == 0 && len(settings.agents) == 0 {
		return setup, nil
	}
	setup.policy = hooks.Build(sources, trusted)
	setup.policy.Version = version
	for _, warning := range setup.policy.Warnings {
		output.Warnf(stderr, "%s", warning)
	}
	var untrustedAgents []string
	for _, source := range settings.agents {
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
