package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/config"
)

func coordinatorProfile() config.Profile {
	plan := true
	prompt := "coordinate"
	return config.Profile{
		DisabledTools: []string{"WebFetch"},
		Main:          &config.MainSession{Plan: &plan, DisabledTools: []string{"Edit", "Write"}, SystemPrompt: &prompt},
	}
}

func TestResolveSessionLayersSplitsMainFromSubagents(t *testing.T) {
	layers := resolveSessionLayers(coordinatorProfile(), baseFlagValues{Changed: map[string]bool{}})
	if !layers.plan || !layers.disabledTools["Edit"] || layers.disabledTools["WebFetch"] {
		t.Fatalf("main layer: plan=%v disabled=%v", layers.plan, layers.disabledTools)
	}
	if layers.mainPrompt == nil || *layers.mainPrompt != "coordinate" {
		t.Fatalf("main prompt = %v", layers.mainPrompt)
	}
	sub := layers.subagents
	if sub == nil || sub.ReadOnly == nil || *sub.ReadOnly || !sub.DisabledTools["WebFetch"] || sub.DisabledTools["Edit"] {
		t.Fatalf("subagent layer = %+v", sub)
	}
}

func TestResolveSessionLayersWithoutMainBlock(t *testing.T) {
	layers := resolveSessionLayers(config.Profile{DisabledTools: []string{"WebFetch"}}, baseFlagValues{PlanMode: true, Changed: map[string]bool{}})
	if layers.subagents != nil || layers.mainPrompt != nil || !layers.plan || !layers.disabledTools["WebFetch"] {
		t.Fatalf("layers = %+v, want today's single layer", layers)
	}
}

// CLI flags set both layers, so --plan still keeps every agent read-only and
// the mode is not locked.
func TestResolveSessionLayersCLIFlagsApplyToBoth(t *testing.T) {
	flags := baseFlagValues{
		PlanMode:      true,
		DisabledTools: stringListFlag{"Bash"},
		SystemPrompt:  "from flag",
		Changed:       map[string]bool{"plan": true, "disable-tool": true, "system-prompt": true},
	}
	layers := resolveSessionLayers(coordinatorProfile(), flags)
	sub := layers.subagents
	if !layers.plan || sub == nil || sub.ReadOnly != nil {
		t.Fatalf("plan=%v subagents=%+v, want both in plan mode and no fixed subagent mode", layers.plan, sub)
	}
	if !layers.disabledTools["Bash"] || layers.disabledTools["Edit"] || !sub.DisabledTools["Bash"] || sub.DisabledTools["WebFetch"] {
		t.Fatalf("disabled: main=%v subagents=%v, want --disable-tool on both", layers.disabledTools, sub.DisabledTools)
	}
	if layers.mainPrompt != nil {
		t.Fatal("--system-prompt must replace the main block's prompt")
	}
}

// A runtime built from a coordinator profile keeps the session read-only,
// writable for subagents, and refuses ACP mode switches.
func TestBuildRuntimeCoordinatorProfile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CARETZ_CONFIG_ROOT", "")
	workspace, root := t.TempDir(), t.TempDir()
	writeTestFile(t, filepath.Join(root, "config.json"), `{"profile":"coord","profiles":{"coord":{"main":{"plan":true,"disabledTools":["Edit"],"systemPrompt":"coordinate"}}}}`)
	var stderr strings.Builder
	rt, code := BuildRuntime(t.Context(), []string{"--workspace", workspace, "--config-root", root, "--base-url", "http://localhost:8000/v1", "--model", "test-model"}, &stderr)
	if code != 0 {
		t.Fatalf("runtime: %d %s", code, stderr.String())
	}
	if !rt.PlanMode || !rt.ToolRegistry.PlanModeLocked() || rt.ToolRegistry.IsToolEnabled("Edit") {
		t.Fatalf("session: plan=%v locked=%v edit=%v", rt.PlanMode, rt.ToolRegistry.PlanModeLocked(), rt.ToolRegistry.IsToolEnabled("Edit"))
	}
	if child := rt.ToolRegistry.ForSubagent(); child.PlanMode() || !child.IsToolEnabled("Edit") {
		t.Fatalf("subagents: plan=%v edit=%v", child.PlanMode(), child.IsToolEnabled("Edit"))
	}
	if !strings.HasPrefix(rt.SystemPromptBase, "coordinate") || rt.SubagentSystemPromptBase == "" || strings.Contains(rt.SubagentSystemPromptBase, "coordinate") {
		t.Fatalf("prompts: session=%q subagents=%q", rt.SystemPromptBase, rt.SubagentSystemPromptBase)
	}

	server := &acpServer{rt: rt}
	if err := server.switchACPMode(&acpSession{cwd: workspace}, acpModeBuild); err == nil || !strings.Contains(err.Error(), "can't be switched") {
		t.Fatalf("ACP switch to build: %v", err)
	}
	for _, option := range server.configOptionsForSession(nil) {
		if option["id"] == "mode" {
			if modes := option["options"].([]map[string]any); len(modes) != 1 || modes[0]["value"] != acpModePlan {
				t.Fatalf("ACP modes = %v, want only plan", modes)
			}
		}
	}
}

func TestResolveSessionLayersPeerBotIgnoresMainBlock(t *testing.T) {
	layers := resolveSessionLayers(coordinatorProfile(), baseFlagValues{PeerBot: true, Changed: map[string]bool{}})
	if layers.plan || layers.subagents != nil || layers.disabledTools["Edit"] {
		t.Fatalf("peer layers = %+v, want the profile without its main block", layers)
	}
}
