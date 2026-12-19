//go:build e2e

package e2e

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var toolOutput = story.NewFeature("Keeping oversized tool output",
	"As a developer\n"+
		"I want caretz to keep long tool results available\n"+
		"So that the assistant can inspect details beyond the preview")

const longReportCommand = `awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'`
const savedReportPattern = ".caretz/tool-output/*/Bash-*.txt"
const savedReportPlaceholder = "$SAVED_REPORT"
const reportNeedle = "needle only in the middle"

func TestSavedToolOutputInPlanAndSubagent(t *testing.T) {
	s := toolOutput.Scenario(t, "the assistant and a subagent can inspect saved output in plan mode")
	checkSavedReport(t, s, "--plan")
}

func TestSavedToolOutputInNormalModeAndSubagent(t *testing.T) {
	s := toolOutput.Scenario(t, "the assistant and a subagent can inspect saved output in normal mode")
	checkSavedReport(t, s)
}

func checkSavedReport(t *testing.T, s *story.Story, flags ...string) {
	t.Helper()
	expand := s.LLM.Expand
	s.LLM.Expand = func(arguments string) string {
		arguments = expand(arguments)
		if !strings.Contains(arguments, savedReportPlaceholder) {
			return arguments
		}
		matches, err := filepath.Glob(filepath.Join(s.Env.Workspace, savedReportPattern))
		if err != nil || len(matches) != 1 {
			t.Errorf("expected one saved report, got %v, error %v", matches, err)
			return arguments
		}
		encoded, _ := json.Marshal(filepath.ToSlash(matches[0]))
		return strings.ReplaceAll(arguments, savedReportPlaceholder, string(encoded[1:len(encoded)-1]))
	}

	read := story.Calls("Read", `{"file_path":"$SAVED_REPORT","offset":2001,"limit":1}`)
	grep := story.Calls("Grep", `{"pattern":"needle only in the middle","path":"$SAVED_REPORT"}`)
	bash := story.RunsCommand(`sed -n '2001p' "$SAVED_REPORT"`)
	s.Given().
		File(".caretz/agents/reviewer.md", "---\ndescription: Inspect reports\nmode: subagent\n---\nRead the report and summarize it.\n").
		Model(story.RunsCommand(longReportCommand).ID("report")).
		Model(read.ID("page"), grep.ID("search"), bash.ID("shell")).
		Model(story.Delegates("reviewer", "inspect the saved report")).
		Model(read.As("reviewer").ID("child-page"), grep.As("reviewer").ID("child-search"), bash.As("reviewer").ID("child-shell")).
		Model(story.Replies("I inspected the saved report.").As("reviewer")).
		Model(story.Replies("Finished checking the report."))
	s.When().Ask("Inspect the report, then delegate another review.", flags...)
	s.Then().Succeeds().Request(2).
		ToolResult("report", story.Contains("Full output: ")).
		ToolResult("report", story.Contains("/.caretz/tool-output/")).
		ToolResult("report", story.Not(story.Contains(reportNeedle)))
	s.Then().Request(3).
		ToolResult("page", story.Contains(reportNeedle)).
		ToolResult("search", story.Contains(reportNeedle)).
		ToolResult("shell", story.Contains(reportNeedle))
	s.Then().Request(5).
		ToolResult("child-page", story.Contains(reportNeedle)).
		ToolResult("child-search", story.Contains(reportNeedle)).
		ToolResult("child-shell", story.Contains(reportNeedle))
}

func TestSandboxCannotModifySavedToolOutput(t *testing.T) {
	s := sandbox.Scenario(t, "caretz can read saved tool output but Bash cannot append to it or remove it")
	s.Given().
		Model(story.RunsCommand(longReportCommand).ID("report")).
		Model(story.RunsCommand(`set -- ` + savedReportPattern + `; test "$#" -eq 1 && test -f "$1" && { if printf 'changed\n' >> "$1"; then echo 'append allowed'; else echo 'append denied'; fi; if rm "$1"; then echo 'remove allowed'; else echo 'remove denied'; fi; }`).ID("modify")).
		Model(story.RunsCommand(`set -- ` + savedReportPattern + `; test "$#" -eq 1 && cmp -s "$1" <(` + longReportCommand + `) && echo 'saved report unchanged'`).ID("compare")).
		Model(story.Replies("The saved report is unchanged."))
	s.When().Ask("Check whether Bash can modify the saved report.")
	s.Then().Succeeds().Request(2).
		ToolResult("report", story.Contains("Full output: "))
	s.Then().Request(3).
		ToolResult("modify", story.Contains("append denied")).
		ToolResult("modify", story.Contains("remove denied"))
	s.Then().Request(4).
		ToolResult("compare", story.Contains("saved report unchanged"))
}

func TestIncognitoLargeToolResultWritesNothing(t *testing.T) {
	s := toolOutput.Scenario(t, "incognito shows a preview without saving tool output")
	s.Given().
		Model(story.RunsCommand(longReportCommand).ID("report")).
		Model(story.Replies("Inspected the report."))
	s.When().Ask("Inspect the report.", "--incognito")
	s.Then().Succeeds().
		Missing(".caretz/tool-output").
		Request(2).ToolResult("report", story.Contains("not saved in incognito mode"))
}
