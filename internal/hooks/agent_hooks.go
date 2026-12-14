package hooks

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// TrustAgentHooks records the frontmatter hooks of the agent file at path as
// trusted, as they read now. ForAgent adds them to that agent's sessions only
// while the file still has these hooks, so an edit made after caretz started
// isn't trusted by accident.
func (p *Policy) TrustAgentHooks(path string, hooks json.RawMessage) {
	if p == nil || !hasContent(hooks) {
		return
	}
	if p.agentHooks == nil {
		p.agentHooks = map[string]string{}
	}
	p.agentHooks[path] = string(compactJSON(hooks))
}

// ForAgent returns the policy for a subagent or peer bot defined in the file
// at path: this policy plus the hooks in the agent's frontmatter. Hooks that
// weren't trusted when caretz started, or that changed since, are left out,
// and warning says why. For a subagent, Stop hooks become SubagentStop, as
// in Claude Code, since its turn end fires SubagentStop. The receiver isn't
// changed.
func (p *Policy) ForAgent(path string, hooks json.RawMessage, subagent bool) (policy *Policy, warning string) {
	if !hasContent(hooks) || (p != nil && p.hooksDisabled) {
		return p, ""
	}
	if p == nil || p.agentHooks[path] != string(compactJSON(hooks)) {
		return p, fmt.Sprintf("hooks in %s skipped: they aren't trusted, or changed since caretz started; workspace agent hooks need --trust-workspace-hooks", path)
	}
	clone := p.clone()
	seen := map[string]bool{}
	for event, handlers := range clone.hooks {
		for _, handler := range handlers {
			seen[string(event)+"\x00"+handler.key()] = true
		}
	}
	if subagent {
		hooks = stopAsSubagentStop(hooks)
	}
	before := len(clone.Warnings)
	clone.addHooks(Source{Path: path, Scope: ScopeHome, Hooks: hooks}, seen)
	if len(clone.Warnings) > before {
		warning = fmt.Sprint(clone.Warnings[before:])
	}
	return clone, warning
}

// stopAsSubagentStop moves Stop matcher groups to SubagentStop. Hooks that
// don't parse are returned as they are; addHooks reports them.
func stopAsSubagentStop(hooks json.RawMessage) json.RawMessage {
	var events map[string][]json.RawMessage
	if err := json.Unmarshal(hooks, &events); err != nil || len(events[string(Stop)]) == 0 {
		return hooks
	}
	events[string(SubagentStop)] = append(events[string(SubagentStop)], events[string(Stop)]...)
	delete(events, string(Stop))
	converted, err := json.Marshal(events)
	if err != nil {
		return hooks
	}
	return converted
}

// clone copies the policy deep enough that adding hooks to the copy leaves
// the original alone.
func (p *Policy) clone() *Policy {
	clone := *p
	clone.hooks = make(map[Event][]boundHandler, len(p.hooks))
	for event, handlers := range p.hooks {
		clone.hooks[event] = slices.Clone(handlers)
	}
	clone.Warnings = slices.Clone(p.Warnings)
	clone.agentHooks = maps.Clone(p.agentHooks)
	return &clone
}
