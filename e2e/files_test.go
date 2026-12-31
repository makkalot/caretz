//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var files = story.NewFeature("Working with files",
	"As a developer\n"+
		"I want caretz to read and change the files in my project\n"+
		"So that it can make the changes I ask for")

func TestFilesReads(t *testing.T) {
	s := files.Scenario(t, "caretz reads a file to answer my question")
	s.Given().
		File("main.go", "package main\n\nfunc main() {}\n").
		Model(story.Reads("main.go")).
		Model(story.Replies("main.go has an empty main function"))
	s.When().Ask("what does main.go do?")
	s.Then().
		Succeeds().
		Stdout(story.Contains("empty main function")).
		Saw(story.Contains("func main() {}"))
}

func TestFilesReadsNonEnglishText(t *testing.T) {
	s := files.Scenario(t, "caretz reads a long file of non-English text")
	s.Describe("Caretz checks the first 4096 bytes to tell text from binary. Here that cut falls inside a character.")
	s.Given().
		LargeFile("notes.txt", "日本\n", 800).
		Model(story.Reads("notes.txt")).
		Model(story.Replies("The notes repeat the word for Japan"))
	s.When().Ask("what do my notes say?")
	s.Then().
		Succeeds().
		Saw(story.Contains("1: 日本")).
		Saw(story.Not(story.Contains("Binary file contents are not shown")))
}

func TestFilesSearchCutsLongLinesBetweenCharacters(t *testing.T) {
	s := files.Scenario(t, "searching a very long line of non-English text shows whole characters")
	s.Describe("Grep shows 500 characters of a line. Cutting this one after 500 bytes would split a character.")
	s.Given().
		LargeFile("notes.txt", "日本 ", 800).
		Model(story.Calls("Grep", `{"pattern":"日本","path":"notes.txt"}`).ID("search")).
		Model(story.Replies("The notes repeat the word for Japan"))
	s.When().Ask("where do my notes mention Japan?")
	s.Then().
		Succeeds().
		Request(2).
		ToolResult("search", story.Contains("日本 ... [truncated]")).
		ToolResult("search", story.Not(story.Contains("\uFFFD")))
}

func TestFilesWrites(t *testing.T) {
	s := files.Scenario(t, "caretz creates a new file")
	s.Given().
		Model(story.Writes("docs/notes.md", "# Notes\n")).
		Model(story.Replies("I created docs/notes.md"))
	s.When().Ask("start a notes file in docs")
	s.Then().
		Succeeds().
		File("docs/notes.md", story.Equals("# Notes\n"))
}

func TestFilesEdits(t *testing.T) {
	s := files.Scenario(t, "caretz changes part of a file and leaves the rest alone")
	s.Given().
		File("config.yaml", "port: 8080\nhost: localhost\n").
		Model(story.Edits("config.yaml", "port: 8080", "port: 9090")).
		Model(story.Replies("The port is now 9090"))
	s.When().Ask("change the port to 9090")
	s.Then().
		Succeeds().
		File("config.yaml", story.Equals("port: 9090\nhost: localhost\n"))
}

func TestFilesMultiEdit(t *testing.T) {
	s := files.Scenario(t, "caretz changes several places in a file in one call")
	s.Describe("MultiEdit takes Claude Code's fields; replace_all changes every match.")
	s.Given().
		File("config.yaml", "port: 8080\nhost: localhost\nadmin_host: localhost\n").
		Model(story.Calls("MultiEdit", `{"file_path":"config.yaml","edits":[`+
			`{"old_string":"port: 8080","new_string":"port: 9090"},`+
			`{"old_string":"localhost","new_string":"example.com","replace_all":true}]}`)).
		Model(story.Replies("Port and hosts are updated"))
	s.When().Ask("move the service to example.com on port 9090")
	s.Then().
		Succeeds().
		File("config.yaml", story.Equals("port: 9090\nhost: example.com\nadmin_host: example.com\n"))
}

func TestFilesEditRefusesTheOldFields(t *testing.T) {
	s := files.Scenario(t, "an Edit call with the old field names is refused with a hint")
	s.Describe("Saved sessions show Edit's old shape; a model that copies it is told the new fields.")
	s.Given().
		File("config.yaml", "port: 8080\n").
		Model(story.Calls("Edit", `{"file_path":"config.yaml","edits":[{"old_text":"port: 8080","new_text":"port: 9090"}]}`).ID("old")).
		Model(story.Replies("I'll retry with old_string"))
	s.When().Ask("change the port to 9090")
	s.Then().
		Succeeds().
		File("config.yaml", story.Equals("port: 8080\n")).
		LastRequest().ToolResult("old", story.Contains("use old_string and new_string"))
}
