package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// knownDifferences lists fields of Claude Code's hook input that caretz
// sends differently on purpose, with the reason. Keys are "<event> <field
// path>", or "<event>:<tool> <field path>" for one tool's calls. A
// difference the comparison finds that isn't listed here fails the test:
// fix caretz, or add it here and to docs/customization/claude-code.md.
var knownDifferences = map[string]string{
	"Stop background_tasks":              "caretz has no Claude-style background task list to report",
	"SubagentStop background_tasks":      "caretz has no Claude-style background task list to report",
	"Stop session_crons":                 "caretz has no scheduled session tasks",
	"SubagentStop session_crons":         "caretz has no scheduled session tasks",
	"SubagentStop agent_transcript_path": "a caretz subagent's transcript is its own session; transcript_path names it",
	"PostToolUse:Read tool_response":     "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:Edit tool_response":     "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:Write tool_response":    "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:Glob tool_response":     "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:Grep tool_response":     "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:WebFetch tool_response": "caretz sends the result text; only Bash gets Claude's object",
	"PostToolUse:Agent tool_response":    "caretz sends the subagent's answer as text",
}

// isKnownDifference reports whether field of event, for a call to tool when
// tool isn't empty, is listed in knownDifferences.
func isKnownDifference(event, tool, field string) bool {
	if _, ok := knownDifferences[event+" "+field]; ok {
		return true
	}
	_, ok := knownDifferences[event+":"+tool+" "+field]
	return tool != "" && ok
}

// claudeRecordings returns the payloads scripts/record-claude-hooks.sh saved
// from real Claude Code, one directory per Claude version.
func claudeRecordings(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "claude", "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skip("no Claude Code recordings; run scripts/record-claude-hooks.sh")
	}
	return files
}

func readRecording(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(data, &payload); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return payload
}

// TestClaudeGoldenHookInput checks that for every payload Claude Code sent a
// hook, caretz sends the same event with every field Claude sends, each with
// the same JSON type. Values that differ per run (ids, paths, text) aren't
// compared, and fields only caretz sends (caretz.*) are allowed.
func TestClaudeGoldenHookInput(t *testing.T) {
	for _, path := range claudeRecordings(t) {
		t.Run(filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path)), func(t *testing.T) {
			claude := readRecording(t, path)
			event, _ := claude["hook_event_name"].(string)
			got, err := caretzInputFor(claude)
			if err != nil {
				t.Fatal(err)
			}
			tool, _ := claude["tool_name"].(string)
			for _, problem := range compareInput(event, tool, "", claude, got) {
				t.Error(problem)
			}
		})
	}
}

// caretzInputFor fires the event a Claude payload records through a caretz
// policy with a recording hook on every event, and returns what that hook
// got on stdin.
func caretzInputFor(claude map[string]any) (map[string]any, error) {
	event, _ := claude["hook_event_name"].(string)
	recorder := `[{"hooks":[{"type":"command","command":"record"}]}]`
	var all []string
	for supported := range supportedEvents {
		all = append(all, fmt.Sprintf("%q:%s", supported, recorder))
	}
	source := Source{Path: "home.json", Scope: ScopeHome, Anchor: "/work", Hooks: json.RawMessage("{" + strings.Join(all, ",") + "}")}
	policy := Build([]Source{source}, true)
	runner := &fakeRunner{}
	env := testEnv(runner)
	env.TranscriptPath = "/home/user/.caretz/sessions/s1/context.jsonpl"
	// What a session fills from its model and turn; the agent's
	// TestHookEnvDescribesTheSession checks it does.
	env.PromptID, env.Model, env.Effort, env.ContextWindow = "m1", "some-model", "medium", 200000
	// A call recorded inside a Claude subagent runs in a caretz subagent too.
	if agentType, ok := claude["agent_type"].(string); ok {
		env.AgentType, env.AgentID = agentType, "child-1"
	}
	ctx := context.Background()

	claudeTool, _ := claude["tool_name"].(string)
	tool := caretzToolName(claudeTool)
	input, _ := claude["tool_input"].(map[string]any)
	arguments, err := CaretzArguments(tool, input)
	if err != nil {
		return nil, err
	}
	switch Event(event) {
	case PreToolUse:
		policy.PreToolUse(ctx, env, tool, "toolu_1", arguments)
	case PostToolUse:
		policy.PostToolUse(ctx, env, tool, "toolu_1", arguments, "output", false, time.Second)
	case PostToolUseFailure:
		policy.PostToolUse(ctx, env, tool, "toolu_1", arguments, "error", true, time.Second)
	case UserPromptSubmit:
		prompt, _ := claude["prompt"].(string)
		policy.UserPromptSubmit(ctx, env, prompt)
	case Stop, SubagentStop:
		policy.Stop(ctx, env, "done", false, Event(event) == SubagentStop)
	case SessionStart:
		source, _ := claude["source"].(string)
		policy.SessionStart(ctx, env, source)
	case SessionEnd:
		reason, _ := claude["reason"].(string)
		policy.SessionEnd(ctx, env, reason)
	default:
		return nil, fmt.Errorf("caretz doesn't fire %q", event)
	}
	got := runner.inputs["record"]
	if got == nil {
		return nil, fmt.Errorf("caretz ran no hook for %s", event)
	}
	return got, nil
}

// compareInput returns a line for every field of claude that got lacks or
// holds as another JSON type, descending into objects. tool is the Claude
// tool the event is for, or "".
func compareInput(event, tool, prefix string, claude, got map[string]any) []string {
	keys := make([]string, 0, len(claude))
	for key := range claude {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var problems []string
	for _, key := range keys {
		field := prefix + key
		if isKnownDifference(event, tool, field) {
			continue
		}
		value, ok := got[key]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s: Claude sends %s (%s), caretz doesn't", event, field, jsonType(claude[key])))
			continue
		}
		if want, have := jsonType(claude[key]), jsonType(value); want != have {
			problems = append(problems, fmt.Sprintf("%s: %s is %s in Claude, %s in caretz", event, field, want, have))
			continue
		}
		claudeObject, isObject := claude[key].(map[string]any)
		if gotObject, ok := value.(map[string]any); isObject && ok {
			problems = append(problems, compareInput(event, tool, field+".", claudeObject, gotObject)...)
		}
	}
	return problems
}

// jsonType names the JSON type of a decoded value.
func jsonType(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64, json.Number:
		return "number"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", value)
}

// TestCaretzInputForFiresEveryEvent checks the golden test's plumbing
// without recordings: each event caretz supports fires its hook.
func TestCaretzInputForFiresEveryEvent(t *testing.T) {
	for event := range supportedEvents {
		claude := map[string]any{"hook_event_name": string(event)}
		switch event {
		case PreToolUse, PostToolUse, PostToolUseFailure:
			claude["tool_name"] = "Bash"
			claude["tool_input"] = map[string]any{"command": "ls", "timeout": float64(5000)}
		}
		got, err := caretzInputFor(claude)
		if err != nil {
			t.Errorf("%s: %v", event, err)
			continue
		}
		if got["hook_event_name"] != string(event) {
			t.Errorf("%s: hook_event_name = %v", event, got["hook_event_name"])
		}
	}
}

func TestCompareInputReportsMissingAndMistypedFields(t *testing.T) {
	claude := map[string]any{
		"session_id":    "a",
		"tool_response": map[string]any{"stdout": "hi"},
		"tool_input":    map[string]any{"command": "ls", "description": "list"},
	}
	got := map[string]any{
		"session_id":    "b",
		"tool_response": "hi",
		"tool_input":    map[string]any{"command": "ls"},
		"caretz":        map[string]any{},
	}
	problems := compareInput("PostToolUse", "Bash", "", claude, got)
	want := []string{
		"PostToolUse: Claude sends tool_input.description (string), caretz doesn't",
		"PostToolUse: tool_response is object in Claude, string in caretz",
	}
	if strings.Join(problems, "\n") != strings.Join(want, "\n") {
		t.Fatalf("problems =\n%s\nwant\n%s", strings.Join(problems, "\n"), strings.Join(want, "\n"))
	}
}
