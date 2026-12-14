package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/makkalot/caretz/internal/hooks"
	"github.com/makkalot/caretz/lib/llm"
)

// knownToolInputDifferences lists tool_input fields Claude Code sends that no
// caretz tool argument maps to, keyed "<Claude tool>.<field>", with the
// reason. An unlisted one fails TestClaudeGoldenToolInputFields.
var knownToolInputDifferences = map[string]string{
	"Bash.description": "caretz's Bash takes no description; a hook reading it gets nothing",
	"WebFetch.prompt":  "caretz's WebFetch returns the page instead of running a prompt over it",
}

// TestClaudeGoldenToolInputFields checks, for every tool call recorded from
// real Claude Code (scripts/record-claude-hooks.sh), that the caretz tool a
// hook sees under the same name has an argument for each tool_input field
// Claude sent, after hooks.ClaudeInput renames it. A hook script reading
// .tool_input.<field> then finds it in caretz too.
func TestClaudeGoldenToolInputFields(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "hooks", "testdata", "claude", "*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Skip("no Claude Code recordings; run scripts/record-claude-hooks.sh")
	}
	definitions := append(ToolDefinitions(), webFetchToolDefinition(), webSearchToolDefinition())
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Event     string         `json:"hook_event_name"`
			ToolName  string         `json:"tool_name"`
			ToolInput map[string]any `json:"tool_input"`
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		// PreToolUse sees every call once; later events repeat its input.
		if payload.Event != "PreToolUse" {
			continue
		}
		name := filepath.Base(path)
		definition, ok := definitionForClaudeTool(definitions, payload.ToolName)
		if !ok {
			// Tools outside the registry (Agent, TodoWrite) are defined by
			// the agent package; their inputs aren't checked here.
			t.Logf("%s: no registry tool for Claude's %s; not checked", name, payload.ToolName)
			continue
		}
		for _, problem := range missingInputFields(definition, payload.ToolName, payload.ToolInput) {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

func definitionForClaudeTool(definitions []llm.ToolDefinition, claudeName string) (llm.ToolDefinition, bool) {
	for _, definition := range definitions {
		if hooks.ClaudeToolName(definition.Name) == claudeName {
			return definition, true
		}
	}
	return llm.ToolDefinition{}, false
}

// missingInputFields returns a line for each field of Claude's tool_input
// that no argument of definition maps to, checking one level into arrays of
// objects (MultiEdit's edits).
func missingInputFields(definition llm.ToolDefinition, claudeTool string, input map[string]any) []string {
	properties, _ := definition.Parameters["properties"].(map[string]any)
	offered := claudeFieldNames(definition.Name, properties)
	var problems []string
	for _, field := range sortedKeys(input) {
		key := claudeTool + "." + field
		if _, known := knownToolInputDifferences[key]; known {
			continue
		}
		if !offered[field] {
			problems = append(problems, fmt.Sprintf("Claude's %s sends tool_input.%s; caretz's %s has no argument for it", claudeTool, field, definition.Name))
			continue
		}
		items, _ := input[field].([]any)
		schema, _ := properties[field].(map[string]any)
		itemSchema, _ := schema["items"].(map[string]any)
		itemProperties, _ := itemSchema["properties"].(map[string]any)
		for _, item := range items {
			object, ok := item.(map[string]any)
			if !ok || itemProperties == nil {
				continue
			}
			for _, inner := range sortedKeys(object) {
				if _, known := knownToolInputDifferences[key+"[]."+inner]; known {
					continue
				}
				if _, ok := itemProperties[inner]; !ok {
					problems = append(problems, fmt.Sprintf("Claude's %s sends tool_input.%s[].%s; caretz's %s has no argument for it", claudeTool, field, inner, definition.Name))
				}
			}
		}
	}
	return dedupe(problems)
}

// claudeFieldNames returns the tool_input field names a hook sees for a call
// to the caretz tool that sets every argument in properties.
func claudeFieldNames(tool string, properties map[string]any) map[string]bool {
	arguments := map[string]any{}
	for name, schema := range properties {
		kind, _ := schema.(map[string]any)["type"].(string)
		switch kind {
		case "integer", "number":
			arguments[name] = 1
		case "boolean":
			arguments[name] = true
		case "array":
			arguments[name] = []any{}
		case "object":
			arguments[name] = map[string]any{}
		default:
			arguments[name] = "x"
		}
	}
	data, _ := json.Marshal(arguments)
	names := map[string]bool{}
	for name := range hooks.ClaudeInput(tool, string(data)) {
		names[name] = true
	}
	return names
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func dedupe(lines []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		if !seen[line] {
			seen[line] = true
			out = append(out, line)
		}
	}
	return out
}

func TestMissingInputFieldsFollowsClaudeNames(t *testing.T) {
	definitions := append(ToolDefinitions(), webFetchToolDefinition())
	bash, ok := definitionForClaudeTool(definitions, "Bash")
	if !ok {
		t.Fatal("no Bash tool")
	}
	// timeout is caretz's timeout_seconds under Claude's name, so it's offered.
	if problems := missingInputFields(bash, "Bash", map[string]any{"command": "ls", "timeout": float64(1000)}); len(problems) != 0 {
		t.Fatalf("problems = %q, want none", problems)
	}
	problems := missingInputFields(bash, "Bash", map[string]any{"command": "ls", "no_such_field": true})
	if len(problems) != 1 || !strings.Contains(problems[0], "tool_input.no_such_field") {
		t.Fatalf("problems = %q, want the unknown field", problems)
	}
	multi, ok := definitionForClaudeTool(definitions, "MultiEdit")
	if !ok {
		t.Fatal("no MultiEdit tool")
	}
	edits := []any{map[string]any{"old_string": "a", "new_string": "b", "replace_all": false, "extra": 1}}
	problems = missingInputFields(multi, "MultiEdit", map[string]any{"file_path": "/x", "edits": edits})
	if len(problems) != 1 || !strings.Contains(problems[0], "tool_input.edits[].extra") {
		t.Fatalf("problems = %q, want the unknown edit field", problems)
	}
}
