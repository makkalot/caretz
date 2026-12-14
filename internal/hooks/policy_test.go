package hooks

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDefaultModeDontAskIsStricterNotIgnored(t *testing.T) {
	policy := Build([]Source{{Path: "home.json", Scope: ScopeHome, Permissions: json.RawMessage(`{"defaultMode":"dontAsk"}`)}}, true)
	if !policy.DontAsk() {
		t.Fatal("dontAsk not recorded")
	}
	if len(policy.Warnings) != 0 {
		t.Fatalf("dontAsk only narrows, so it shouldn't warn: %q", policy.Warnings)
	}
	if policy.Empty() {
		t.Fatal("a dontAsk-only policy must reach the session")
	}
}

func TestClaudeSandboxBlockIsIgnoredWithAWarning(t *testing.T) {
	policy := Build([]Source{{Path: ".claude/settings.json", Scope: ScopeClaudeProject, IgnoredSandbox: true}}, false)
	if len(policy.Warnings) == 0 || !strings.Contains(policy.Warnings[0], "sandbox ignored") {
		t.Fatalf("warnings = %q", policy.Warnings)
	}
}
