package app

import (
	"maps"
	"strings"

	"github.com/makkalot/caretz"
	"github.com/makkalot/caretz/internal/config"
	"github.com/makkalot/caretz/internal/skills"
)

// sessionLayers splits a profile between the top-level session and its
// subagents. Without a main block both get the same settings.
type sessionLayers struct {
	// plan, enabledTools and disabledTools are the top-level session's.
	plan          bool
	enabledTools  map[string]bool
	disabledTools map[string]bool
	// mainPrompt replaces the profile's prompt for the top-level session;
	// nil keeps it.
	mainPrompt *string
	// subagents is what subagents get instead, or nil when they get the
	// session's tools.
	subagents *caretz.SubagentOptions
}

// resolveSessionLayers lays the profile's main block over the profile for the
// top-level session. flags.PlanMode holds the profile's mode, already
// overridden by --plan. CLI flags win over both layers: --plan,
// --tools and --disable-tool set the session and its subagents alike, and
// --system-prompt or --system-prompt-file replace the main block's prompt.
// A peer bot ignores the main block, because it is a worker, not the session
// a user coordinates from.
func resolveSessionLayers(profile config.Profile, flags baseFlagValues) sessionLayers {
	enabled := profileToolMap(profile.Tools, flags.EnabledTools, flags.Changed["tools"])
	disabled := toolNameMap(resolvedList(profile.DisabledTools, flags.DisabledTools, flags.Changed["disable-tool"]))
	layers := sessionLayers{plan: flags.PlanMode, enabledTools: enabled, disabledTools: disabled}
	main := profile.Main
	if main == nil || flags.PeerBot {
		return layers
	}
	if main.Plan != nil && !flags.Changed["plan"] {
		layers.plan = *main.Plan
	}
	if main.Tools != nil {
		layers.enabledTools = profileToolMap(main.Tools, flags.EnabledTools, flags.Changed["tools"])
	}
	if main.DisabledTools != nil {
		layers.disabledTools = toolNameMap(resolvedList(main.DisabledTools, flags.DisabledTools, flags.Changed["disable-tool"]))
	}
	if main.SystemPrompt != nil && !flags.Changed["system-prompt"] && flags.SystemPromptFile == "" {
		layers.mainPrompt = main.SystemPrompt
	}
	sub := &caretz.SubagentOptions{EnabledTools: maps.Clone(enabled), DisabledTools: maps.Clone(disabled)}
	if layers.plan != flags.PlanMode {
		subPlan := flags.PlanMode
		sub.ReadOnly = &subPlan
	}
	layers.subagents = sub
	return layers
}

// withPromptSuffix appends the embedding program's prompt suffix to prompt.
func withPromptSuffix(prompt, suffix string) string {
	suffix = strings.TrimSpace(suffix)
	if suffix == "" {
		return prompt
	}
	if strings.TrimSpace(prompt) == "" {
		prompt = skills.BaseSystemPrompt
	}
	return strings.TrimSpace(prompt) + "\n\n" + suffix
}
