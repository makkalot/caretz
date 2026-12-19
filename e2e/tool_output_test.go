//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/fakellm"
	"github.com/makkalot/caretz/e2e/harness"
)

func TestSavedToolOutputInPlanAndSubagent(t *testing.T) {
	const marker = "needle only in the middle"
	rows := strings.Repeat("ordinary output row\n", 2000)
	content := rows + marker + "\n" + rows
	const saved = "SAVED_TOOL_OUTPUT"
	server := fakellm.New(t,
		fakellm.Call("Bash", `{"command":"cat report.txt"}`),
		fakellm.Turn{ToolCalls: []fakellm.ToolCall{
			{ID: "page", Name: "Read", Arguments: `{"file_path":"SAVED_TOOL_OUTPUT","offset":2001,"limit":1}`},
			{ID: "search", Name: "Grep", Arguments: `{"pattern":"needle only in the middle","path":"SAVED_TOOL_OUTPUT"}`},
			{ID: "shell", Name: "Bash", Arguments: `{"command":"sed -n '2001p' \"SAVED_TOOL_OUTPUT\""}`},
		}},
		fakellm.Call("CallSubagent", `{"agent":"reviewer","task":"Inspect the saved output."}`),
		fakellm.Turn{ToolCalls: []fakellm.ToolCall{
			{ID: "child-page", Name: "Read", Arguments: `{"file_path":"SAVED_TOOL_OUTPUT","offset":2001,"limit":1}`},
			{ID: "child-search", Name: "Grep", Arguments: `{"pattern":"needle only in the middle","path":"SAVED_TOOL_OUTPUT"}`},
			{ID: "child-shell", Name: "Bash", Arguments: `{"command":"sed -n '2001p' \"SAVED_TOOL_OUTPUT\""}`},
		}},
		fakellm.Text("I inspected the saved output."),
		fakellm.Text("Finished checking the report."),
	)
	env := harness.New(t, server.URL, fakellm.Model)
	env.WriteFile("report.txt", content)
	env.WriteFile(".caretz/agents/reviewer.md", "---\ndescription: Inspect reports\nmode: subagent\n---\nRead the report and summarize it.\n")
	findSaved := func() []string {
		matches, err := filepath.Glob(filepath.Join(env.Workspace, ".caretz", "tool-output", "*", "Bash-*.txt"))
		if err != nil {
			t.Errorf("glob saved output: %v", err)
		}
		return matches
	}
	server.Expand = func(arguments string) string {
		if !strings.Contains(arguments, saved) {
			return arguments
		}
		matches := findSaved()
		if len(matches) != 1 {
			t.Errorf("expected one saved report, got %v", matches)
			return arguments
		}
		encoded, _ := json.Marshal(matches[0])
		return strings.ReplaceAll(arguments, saved, string(encoded[1:len(encoded)-1]))
	}
	env.Run("-p", "Inspect the report, then delegate another review.", "--plan").Success()
	paths := findSaved()
	if len(paths) != 1 {
		t.Fatalf("expected one saved report, got %v", paths)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil || string(data) != content {
		t.Fatalf("saved report: got %d bytes, want %d, error %v", len(data), len(content), err)
	}
	requests := server.Requests()
	if len(requests) != 6 {
		t.Fatalf("got %d requests, want six", len(requests))
	}
	if preview := requests[1].LastMessage().Content; !strings.Contains(preview, paths[0]) || strings.Contains(preview, marker) {
		t.Fatalf("model did not receive a preview with its saved path")
	}
	for _, scope := range []struct {
		request int
		prefix  string
	}{{2, ""}, {4, "child-"}} {
		for _, id := range []string{"page", "search", "shell"} {
			id = scope.prefix + id
			result, ok := requests[scope.request].ToolResult(id)
			if !ok || !strings.Contains(result.Content, marker) {
				t.Errorf("%s did not read the saved file: %q", id, result.Content)
			}
		}
	}
}

func TestIncognitoLargeToolResultWritesNothing(t *testing.T) {
	server := fakellm.New(t,
		fakellm.Call("Bash", `{"command":"cat report.txt"}`),
		fakellm.Text("Inspected the report."),
	)
	env := harness.New(t, server.URL, fakellm.Model)
	env.WriteFile("report.txt", strings.Repeat("report row\n", 5000))
	env.Run("-p", "Inspect the report.", "--incognito").Success()
	requests := server.Requests()
	if len(requests) != 2 || !strings.Contains(requests[1].LastMessage().Content, "not saved in incognito mode") {
		t.Fatal("model did not receive the incognito preview")
	}
	if _, err := os.Lstat(filepath.Join(env.Workspace, ".caretz", "tool-output")); !os.IsNotExist(err) {
		t.Fatalf("expected no tool-output directory, got %v", err)
	}
}
