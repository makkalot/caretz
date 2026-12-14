package hooks

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestForAgentAddsTrustedHooks(t *testing.T) {
	policy := Build([]Source{{
		Path: "home.json", Scope: ScopeHome,
		Hooks: json.RawMessage(`{"Stop":[{"hooks":[{"type":"command","command":"general"}]}]}`),
	}}, true)
	agentHooks := json.RawMessage(`{"Stop": [{"hooks": [{"type": "command", "command": "agent-only"}]}]}`)
	// Recorded in another spelling: compared as compact JSON.
	policy.TrustAgentHooks("/agents/impl.md", json.RawMessage(`{"Stop":[{"hooks":[{"type":"command","command":"agent-only"}]}]}`))

	withAgent, warning := policy.ForAgent("/agents/impl.md", agentHooks, false)
	if warning != "" {
		t.Fatalf("warning = %q", warning)
	}
	if got := commands(withAgent, Stop); got != "general,agent-only" {
		t.Fatalf("agent Stop hooks = %s", got)
	}
	if got := commands(policy, Stop); got != "general" {
		t.Fatalf("ForAgent changed the shared policy: %s", got)
	}

	// A subagent's turn end fires SubagentStop, so its Stop hooks move there.
	child, _ := policy.ForAgent("/agents/impl.md", agentHooks, true)
	if got := commands(child, SubagentStop); got != "agent-only" {
		t.Fatalf("subagent SubagentStop hooks = %s", got)
	}
	if got := commands(child, Stop); got != "general" {
		t.Fatalf("subagent Stop hooks = %s", got)
	}
}

func TestForAgentSkipsUntrustedOrChangedHooks(t *testing.T) {
	policy := Build(nil, true)
	trusted := json.RawMessage(`{"Stop":[{"hooks":[{"type":"command","command":"a"}]}]}`)
	policy.TrustAgentHooks("/agents/impl.md", trusted)

	for name, test := range map[string]struct {
		path  string
		hooks string
	}{
		"changed since start": {"/agents/impl.md", `{"Stop":[{"hooks":[{"type":"command","command":"b"}]}]}`},
		"never trusted":       {"/agents/other.md", string(trusted)},
	} {
		got, warning := policy.ForAgent(test.path, json.RawMessage(test.hooks), false)
		if got != policy || !strings.Contains(warning, "skipped") {
			t.Errorf("%s: policy changed=%v warning=%q", name, got != policy, warning)
		}
	}
}

func TestForAgentRespectsDisableAllHooks(t *testing.T) {
	off := true
	policy := Build([]Source{{Path: "home.json", Scope: ScopeHome, DisableAllHooks: &off}}, true)
	agentHooks := json.RawMessage(`{"Stop":[{"hooks":[{"type":"command","command":"a"}]}]}`)
	policy.TrustAgentHooks("/agents/impl.md", agentHooks)
	got, warning := policy.ForAgent("/agents/impl.md", agentHooks, false)
	if got.HasHooks(Stop) || warning != "" {
		t.Fatalf("disableAllHooks should turn agent hooks off too: hooks=%v warning=%q", got.HasHooks(Stop), warning)
	}
}

func TestPolicyWithOnlyAgentHooksIsNotEmpty(t *testing.T) {
	policy := Build(nil, true)
	if !policy.Empty() {
		t.Fatal("a policy with nothing should be empty")
	}
	policy.TrustAgentHooks("/agents/impl.md", json.RawMessage(`{"Stop":[]}`))
	if policy.Empty() {
		t.Fatal("trusted agent hooks must keep the policy, so agent sessions get them")
	}
}

func commands(policy *Policy, event Event) string {
	var names []string
	for _, handler := range policy.hooks[event] {
		names = append(names, handler.Command)
	}
	return strings.Join(names, ",")
}
