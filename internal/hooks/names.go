package hooks

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
)

// claudeNames maps caretz tool names to the Claude Code tool a hook or rule
// written for Claude would name. Tools missing here keep their caretz name.
var claudeNames = map[string]string{
	"Find":         "Glob",
	"Ls":           "LS",
	"CallSubagent": "Agent",
	"UpdateTasks":  "TodoWrite",
	"AskUser":      "AskUserQuestion",
}

// ClaudeToolName returns the Claude Code name for a caretz tool.
func ClaudeToolName(caretzName string) string {
	if name, ok := claudeNames[caretzName]; ok {
		return name
	}
	return caretzName
}

// toolNames lists every name a rule or matcher may use for a caretz tool.
func toolNames(caretzName string) []string {
	names := []string{caretzName}
	if claude := ClaudeToolName(caretzName); claude != caretzName {
		names = append(names, claude)
	}
	if caretzName == "CallSubagent" {
		names = append(names, "Task")
	}
	return names
}

// caretzToolName returns the caretz tool a rule's tool name refers to.
func caretzToolName(name string) string {
	if name == "Task" {
		return "CallSubagent"
	}
	for caretz, claude := range claudeNames {
		if claude == name {
			return caretz
		}
	}
	return name
}

// ClaudeInput converts a caretz tool call's JSON arguments to the input shape
// Claude Code sends hooks for the same tool, so hook scripts written for
// Claude read the same fields. Unknown tools and fields pass through.
func ClaudeInput(caretzName, arguments string) map[string]any {
	input := map[string]any{}
	if arguments != "" {
		_ = json.Unmarshal([]byte(arguments), &input)
	}
	switch caretzName {
	case "Bash":
		if seconds, ok := number(input["timeout_seconds"]); ok {
			delete(input, "timeout_seconds")
			input["timeout"] = int64(seconds * 1000)
		}
	case "Edit":
		edits, _ := input["edits"].([]any)
		converted := make([]any, 0, len(edits))
		for _, raw := range edits {
			edit, _ := raw.(map[string]any)
			converted = append(converted, map[string]any{"old_string": edit["old_text"], "new_string": edit["new_text"]})
		}
		delete(input, "edits")
		if len(converted) == 1 {
			edit := converted[0].(map[string]any)
			input["old_string"], input["new_string"], input["replace_all"] = edit["old_string"], edit["new_string"], false
		} else {
			input["edits"] = converted
		}
	case "CallSubagent":
		if _, ok := input["subagent_type"]; !ok {
			if agent, ok := input["agent"]; ok {
				input["subagent_type"] = agent
			}
		}
		if _, ok := input["prompt"]; !ok {
			if task, ok := input["task"]; ok {
				input["prompt"] = task
			}
		}
	}
	return input
}

// CaretzArguments converts a hook's updatedInput, in Claude's shape, back to
// JSON arguments for the caretz tool.
func CaretzArguments(caretzName string, input map[string]any) (string, error) {
	converted := maps.Clone(input)
	if converted == nil {
		converted = map[string]any{}
	}
	switch caretzName {
	case "Bash":
		if ms, ok := number(converted["timeout"]); ok {
			delete(converted, "timeout")
			converted["timeout_seconds"] = int64(math.Ceil(ms / 1000))
		}
	case "Edit":
		if replaceAll, _ := converted["replace_all"].(bool); replaceAll {
			return "", fmt.Errorf("replace_all is not supported by caretz Edit")
		}
		delete(converted, "replace_all")
		var edits []any
		if old, ok := converted["old_string"]; ok {
			edits = append(edits, map[string]any{"old_text": old, "new_text": converted["new_string"]})
			delete(converted, "old_string")
			delete(converted, "new_string")
		} else if list, ok := converted["edits"].([]any); ok {
			for _, raw := range list {
				edit, ok := raw.(map[string]any)
				if !ok {
					return "", fmt.Errorf("edits must be objects")
				}
				old, hasOld := edit["old_string"]
				if !hasOld {
					old = edit["old_text"]
				}
				replacement, hasNew := edit["new_string"]
				if !hasNew {
					replacement = edit["new_text"]
				}
				edits = append(edits, map[string]any{"old_text": old, "new_text": replacement})
			}
		}
		if edits == nil {
			return "", fmt.Errorf("edit input needs old_string/new_string or edits")
		}
		converted["edits"] = edits
	}
	data, err := json.Marshal(converted)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func number(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int64:
		return float64(v), true
	case int:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}
