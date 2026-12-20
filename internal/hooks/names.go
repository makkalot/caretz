package hooks

import (
	"encoding/json"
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
	// Claude calls caretz's background argument run_in_background.
	if background, ok := input["background"]; ok && (caretzName == "Bash" || caretzName == "CallSubagent") {
		delete(input, "background")
		input["run_in_background"] = background
	}
	switch caretzName {
	case "Bash":
		if seconds, ok := number(input["timeout_seconds"]); ok {
			delete(input, "timeout_seconds")
			input["timeout"] = int64(seconds * 1000)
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
	if background, ok := converted["run_in_background"]; ok && (caretzName == "Bash" || caretzName == "CallSubagent") {
		delete(converted, "run_in_background")
		converted["background"] = background
	}
	switch caretzName {
	case "Bash":
		if ms, ok := number(converted["timeout"]); ok {
			delete(converted, "timeout")
			converted["timeout_seconds"] = int64(math.Ceil(ms / 1000))
		}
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
