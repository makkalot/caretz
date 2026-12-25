//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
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
	resolveSavedReport(t, s, savedReportPattern)

	read := story.Calls("Read", `{"file_path":"$SAVED_REPORT","offset":2001,"limit":1}`)
	grep := story.Calls("Grep", `{"pattern":"needle only in the middle","path":"$SAVED_REPORT"}`)
	bash := story.RunsCommand(`sed -n '2001p' "$SAVED_REPORT"`)
	s.Given().
		Trust(".").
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

func resolveSavedReport(t *testing.T, s *story.Story, pattern string) {
	t.Helper()
	expand := s.LLM.Expand
	s.LLM.Expand = func(arguments string) string {
		arguments = expand(arguments)
		if !strings.Contains(arguments, savedReportPlaceholder) {
			return arguments
		}
		matches, err := filepath.Glob(filepath.Join(s.Env.Workspace, pattern))
		if err != nil || len(matches) != 1 {
			t.Errorf("expected one saved report, got %v, error %v", matches, err)
			return arguments
		}
		encoded, _ := json.Marshal(filepath.ToSlash(matches[0]))
		return strings.ReplaceAll(arguments, savedReportPlaceholder, string(encoded[1:len(encoded)-1]))
	}
}

func TestProjectSearchLeavesOutSavedToolOutput(t *testing.T) {
	s := toolOutput.Scenario(t, "searching my project without ripgrep installed doesn't find the assistant's own saved output")
	s.Describe("Commands find only the programs in the tools folder, so this also holds where ripgrep is installed.")
	s.Given().
		File("notes.txt", "the "+reportNeedle+" of my notes\n").
		File("tools/awk", "#!/bin/sh\nexec /usr/bin/awk \"$@\"\n").
		File("tools/grep", "#!/bin/sh\nexec /usr/bin/grep \"$@\"\n").
		Model(story.RunsCommand("/bin/chmod +x tools/awk tools/grep; command -v rg || echo no ripgrep").ID("ripgrep")).
		Model(story.RunsCommand(longReportCommand).ID("report")).
		Model(story.Calls("Grep", `{"pattern":"`+reportNeedle+`"}`).ID("search")).
		Model(story.Replies("Your notes mention the needle."))
	s.When().Ask("Make the report, then find the needle in my project.", "--sandbox-env", "PATH=tools")
	s.Then().Succeeds().
		Request(2).ToolResult("ripgrep", story.Contains("no ripgrep"))
	s.Then().Request(3).ToolResult("report", story.Contains("Full output: "))
	s.Then().Request(4).
		ToolResult("search", story.Contains("notes.txt")).
		ToolResult("search", story.Not(story.Contains("tool-output")))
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

func TestFileToolsCannotModifySavedToolOutput(t *testing.T) {
	s := sandbox.Scenario(t, "caretz's file tools cannot change saved tool output")
	s.Describe("$SAVED_REPORT is the path of the saved output.")
	resolveSavedReport(t, s, savedReportPattern)
	s.Given().
		Model(story.RunsCommand(longReportCommand).ID("report")).
		Model(story.Calls("Read", `{"file_path":"$SAVED_REPORT","offset":2001,"limit":1}`).ID("read")).
		Model(
			story.Calls("Write", `{"file_path":"$SAVED_REPORT","content":"changed"}`).ID("write"),
			story.Calls("Edit", `{"file_path":"$SAVED_REPORT","old_string":"needle only in the middle","new_string":"changed"}`).ID("edit"),
			story.Calls("MultiEdit", `{"file_path":"$SAVED_REPORT","edits":[{"old_string":"needle only in the middle","new_string":"changed"}]}`).ID("multi-edit")).
		Model(story.RunsCommand(`cmp -s "$SAVED_REPORT" <(` + longReportCommand + `) && echo 'saved report unchanged'`).ID("compare")).
		Model(story.Replies("The saved report is unchanged."))
	s.When().Ask("Check whether the file tools can modify the saved report.")
	s.Then().Succeeds().Request(3).
		ToolResult("read", story.Contains(reportNeedle))
	s.Then().Request(4).
		ToolResult("write", story.Contains("read-only path")).
		ToolResult("edit", story.Contains("read-only path")).
		ToolResult("multi-edit", story.Contains("read-only path"))
	s.Then().Request(5).
		ToolResult("compare", story.Contains("saved report unchanged"))
}

func TestOldSavedToolOutputIsDeleted(t *testing.T) {
	oldReport := ".caretz/tool-output/earlier-session/Bash-" + strings.Repeat("a", 64) + ".txt"
	recentReport := ".caretz/tool-output/earlier-session/Bash-" + strings.Repeat("b", 64) + ".txt"
	s := toolOutput.Scenario(t, "saved output is deleted after seven days")
	s.Given().
		OldFile(oldReport, "old report", 8).
		OldFile(recentReport, "recent report", 6).
		Model(story.Replies("Hello"))
	s.When().Ask("say hello")
	s.Then().Succeeds().
		Missing(oldReport).
		File(recentReport, story.Equals("recent report"))
}

func TestSavedToolOutputSaysWhenItIsIncomplete(t *testing.T) {
	s := toolOutput.Scenario(t, "the assistant is told when saved output is cut short")
	s.Describe("Caretz captures at most 1 MiB of a command's output.")
	s.Given().
		Model(story.RunsCommand(`awk 'BEGIN { for (i=0; i<60000; i++) print "ordinary output row" }'`).ID("huge")).
		Model(story.Replies("The saved output is incomplete."))
	s.When().Ask("Inspect the huge report.")
	s.Then().Succeeds().
		Request(2).
		ToolResult("huge", story.Contains("Full output: ")).
		ToolResult("huge", story.Contains("The saved file is incomplete (sandbox 1 MiB capture limit)."))
}

func TestSavedToolOutputQuotingTheNoticeIsComplete(t *testing.T) {
	s := toolOutput.Scenario(t, "saved output that only quotes the cut-off notice is not called incomplete")
	s.Describe("Source code or a log may mention the notice; only one at the start of a line counts.")
	s.Given().
		Model(story.RunsCommand(`awk 'BEGIN { print "const notice = \"[output truncated - exceeded 1MB limit]\""; for (i=0; i<5000; i++) print "ordinary output row" }'`).ID("quote")).
		Model(story.Replies("The saved output is complete."))
	s.When().Ask("Inspect the source listing.")
	s.Then().Succeeds().
		Request(2).
		ToolResult("quote", story.Contains("Full output: ")).
		ToolResult("quote", story.Contains("[output truncated - exceeded 1MB limit]")).
		ToolResult("quote", story.Not(story.Contains("The saved file is incomplete")))
}

func TestWebFetchReadsSVGAsText(t *testing.T) {
	s := toolOutput.Scenario(t, "WebFetch shows an SVG image as text")
	s.Given().
		WebsiteOfType("files.test", "image/svg+xml", `<svg xmlns="http://www.w3.org/2000/svg"><text>Deploy pipeline</text></svg>`).
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/pipeline.svg"}`).ID("fetch")).
		Model(story.Replies("It is a diagram of the deploy pipeline."))
	s.When().Ask("What does the diagram show?")
	s.Then().Succeeds().Visited("files.test").
		Request(2).ToolResult("fetch", story.Contains("<text>Deploy pipeline</text>"))
}

func TestWebFetchSaysWhenAPageIsIncomplete(t *testing.T) {
	s := toolOutput.Scenario(t, "the assistant is told when WebFetch read only the start of a page")
	s.Describe("WebFetch reads at most 1 MiB of a page.")
	s.Given().
		LargeWebsite("files.test", "text/plain; charset=utf-8", "ordinary output row\n", 60000).
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/log.txt"}`).ID("fetch")).
		Model(story.Replies("I saw only the start of the log."))
	s.When().Ask("What does the log say?")
	s.Then().Succeeds().Visited("files.test").
		Request(2).ToolResult("fetch", story.Contains("HTTP 1 MiB capture limit"))
}

func TestWebFetchRefusesAnOversizedDownload(t *testing.T) {
	s := toolOutput.Scenario(t, "WebFetch refuses a file over the download limit instead of saving part of it")
	s.Given().
		LargeWebsite("files.test", "application/pdf", "%PDF-1.4 scanned page\n", 1300000).
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/scan.pdf"}`).ID("fetch")).
		Model(story.Replies("The scan is too large to download."))
	s.When().Ask("What does the scan say?")
	s.Then().Succeeds().Visited("files.test").
		Request(2).ToolResult("fetch", story.Contains("larger than the 25 MiB download limit"))
	if saved, _ := filepath.Glob(filepath.Join(s.Env.Workspace, ".caretz/tool-output/*/*")); len(saved) != 0 {
		t.Fatalf("part of the refused file was saved: %v", saved)
	}
}

func TestCancelledCommandKeepsItsLongOutput(t *testing.T) {
	s := toolOutput.Scenario(t, "after I cancel a command, the assistant can still read the long output it had printed")
	s.Describe("$SAVED_REPORT is the path of the saved output.")
	resolveSavedReport(t, s, savedReportPattern)
	s.Given().
		Model(story.RunsCommand(longReportCommand + "; touch printed; sleep 100").ID("report")).
		Model(story.Calls("Read", `{"file_path":"$SAVED_REPORT","offset":2001,"limit":1}`).ID("page")).
		Model(story.Replies("The middle of the report has the needle."))
	s.When().CancelFromEditorAndAsk("Make the report.", "printed", "What was in the middle?")
	s.Then().Request(2).
		ToolResult("report", story.Contains("Full output: ")).
		ToolResult("report", story.Contains("Command interrupted")).
		ToolResult("report", story.Not(story.Contains(reportNeedle)))
	s.Then().Request(3).ToolResult("page", story.Contains(reportNeedle))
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

func TestReadAdvancesPastAnOversizedLine(t *testing.T) {
	s := toolOutput.Scenario(t, "Read shows the start of an oversized line and continues at the next line")
	s.Given().
		Model(story.RunsCommand(`awk 'BEGIN { printf "start:"; for (i=0; i<30000; i++) printf "x"; print ""; print "next line" }' > long.txt`)).
		Model(story.Reads("long.txt").ID("long")).
		Model(story.Calls("Read", `{"file_path":"long.txt","offset":2}`).ID("next")).
		Model(story.Replies("I read the start of the long line and the next line."))
	s.When().Ask("Read the file with the oversized line.")
	s.Then().Succeeds().Request(3).
		ToolResult("long", story.Contains("1: start:xxx")).
		ToolResult("long", story.Contains("Line 1 is 30006 bytes")).
		ToolResult("long", story.Contains("use Bash:")).
		ToolResult("long", story.Contains("cut -c")).
		ToolResult("long", story.Contains("Use offset=2 to continue."))
	s.Then().Request(4).
		ToolResult("next", story.Contains("2: next line")).
		ToolResult("next", story.Not(story.Contains("start:xxx")))
}

func TestRawWebFetchKeepsLinksInSavedPage(t *testing.T) {
	const link = `<a href="/guide/install">Install guide</a>`
	s := toolOutput.Scenario(t, "a raw WebFetch saves the page source so the assistant can find its links")
	s.Describe("$SAVED_REPORT is the path returned by WebFetch. The page is fetched directly,\n" +
		"through a local proxy, even though a Tavily key is set.")
	resolveSavedReport(t, s, ".caretz/tool-output/*/WebFetch-*.txt")
	padding := strings.Repeat("<p>page text</p>\n", 40)
	s.Given().
		Website("page.test", "<!doctype html>\n<html><body>\n"+padding+link+"\n"+padding+"</body></html>\n").
		Website("extract.test", `{"results":[{"raw_content":"Install guide"}]}`).
		Env("HTTP_PROXY", "http://page.test").
		Env("CARETZ_E2E_TAVILY_EXTRACT_URL", "http://extract.test/extract").
		Env("TAVILY_API_KEY", "fake-tavily-key").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/docs","format":"raw","max_bytes":512}`).ID("fetch")).
		Model(story.Calls("Grep", `{"pattern":"href=","path":"$SAVED_REPORT"}`).ID("links")).
		Model(story.Replies("The install guide is at /guide/install."))
	s.When().Ask("Find the link to the install guide.")
	s.Then().Succeeds().Visited("page.test").NotVisited("extract.test").Request(2).
		ToolResult("fetch", story.Contains("</body></html>")).
		ToolResult("fetch", story.Contains("Full output: ")).
		ToolResult("fetch", story.Not(story.Contains(link)))
	s.Then().Request(3).ToolResult("links", story.Contains(link))
}

func TestWebFetchSavesPDFForBash(t *testing.T) {
	s := toolOutput.Scenario(t, "WebFetch saves a PDF that the assistant reads with Bash")
	s.Describe("$SAVED_REPORT is the path returned by WebFetch.")
	resolveSavedReport(t, s, ".caretz/tool-output/*/WebFetch-*.pdf")
	s.Given().
		Website("files.test", "%PDF-1.4\n(Quarterly revenue grew)\n%%EOF\n").
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/report"}`).ID("fetch")).
		Model(story.RunsCommand(`grep -a revenue "$SAVED_REPORT"`).ID("text")).
		Model(story.Replies("Revenue grew."))
	s.When().Ask("What does the PDF report say?")
	s.Then().Succeeds().Visited("files.test").Request(2).
		ToolResult("fetch", story.Contains("Saved file: ")).
		ToolResult("fetch", story.Contains("pdftotext")).
		ToolResult("fetch", story.Not(story.Contains("Quarterly revenue grew")))
	s.Then().Request(3).ToolResult("text", story.Contains("Quarterly revenue grew"))
}

func TestWebFetchSavesImageForLocalImage(t *testing.T) {
	s := toolOutput.Scenario(t, "WebFetch saves an image that the assistant looks at with LocalImage")
	s.Describe("$SAVED_REPORT is the path returned by WebFetch.")
	resolveSavedReport(t, s, ".caretz/tool-output/*/WebFetch-*.gif")
	s.Given().
		Website("files.test", "GIF89a fake image").
		Website("vision.test", `{"choices":[{"message":{"content":"A diagram with three boxes"}}]}`).
		Config(`{"profiles":{"general":{"toolConfig":{"localImage":{"endpoint":"http://vision.test/v1/chat/completions","model":"fake-vision"}}}}}`).
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/diagram"}`).ID("fetch")).
		Model(story.Calls("LocalImage", `{"file_path":"$SAVED_REPORT"}`).ID("look")).
		Model(story.Replies("The diagram has three boxes."))
	s.When().Ask("What does the diagram show?")
	s.Then().Succeeds().Visited("files.test").Visited("vision.test").Request(2).
		ToolResult("fetch", story.Contains("Use LocalImage to look at it."))
	s.Then().Request(3).ToolResult("look", story.Contains("A diagram with three boxes"))
}

func TestIncognitoWebFetchDoesNotSaveFiles(t *testing.T) {
	s := toolOutput.Scenario(t, "incognito refuses to download a file")
	s.Given().
		Website("files.test", "%PDF-1.4\n%%EOF\n").
		Env("HTTP_PROXY", "http://files.test").
		Model(story.Calls("WebFetch", `{"url":"http://93.184.216.34/report"}`).ID("fetch")).
		Model(story.Replies("I can't keep files in this session."))
	s.When().Ask("Fetch the PDF report.", "--incognito")
	s.Then().Succeeds().
		Missing(".caretz/tool-output").
		Request(2).ToolResult("fetch", story.Contains("this session does not save files"))
}

func TestWebFetchSavesPageBeyondRequestedPreview(t *testing.T) {
	const pattern = ".caretz/tool-output/*/WebFetch-*.txt"
	s := toolOutput.Scenario(t, "WebFetch keeps the full page when the assistant requests a short preview")
	s.Describe("$SAVED_REPORT is the path returned by WebFetch.")
	resolveSavedReport(t, s, pattern)
	padding := strings.Repeat("page text ", 64) + "end of paragraph"
	page := padding + "\n" + reportNeedle + "\n" + padding
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	s.Given().
		Website("extract.test", `{"results":[{"raw_content":`+string(encoded)+`}]}`).
		Env("CARETZ_E2E_TAVILY_EXTRACT_URL", "http://extract.test/extract").
		Env("TAVILY_API_KEY", "fake-tavily-key").
		Model(story.Calls("WebFetch", `{"url":"https://docs.test/report","max_bytes":512}`).ID("fetch")).
		Model(story.Calls("Read", `{"file_path":"$SAVED_REPORT","offset":3,"limit":1}`).ID("page")).
		Model(story.Replies("I read the part beyond the preview."))
	s.When().Ask("Fetch the report and inspect its middle.")
	s.Then().Succeeds().Visited("extract.test").Request(2).
		ToolResult("fetch", story.Contains("Full output: ")).
		ToolResult("fetch", story.Matches(`(?s)\A.{1,512}\z`)).
		ToolResult("fetch", story.Not(story.Contains(reportNeedle)))
	s.Then().Request(3).ToolResult("page", story.Contains("3: "+reportNeedle))

	matches, err := filepath.Glob(filepath.Join(s.Env.Workspace, pattern))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected one saved page, got %v, error %v", matches, err)
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, body, ok := strings.Cut(string(data), "\n"); !ok || body != page {
		t.Fatal("saved WebFetch output did not contain the full page")
	}
}
