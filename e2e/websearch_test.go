//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var websearch = story.NewFeature("Searching the web",
	"As a developer\n"+
		"I want caretz's web search to keep working when one search service fails\n"+
		"So that a used-up quota or an outage does not stop my task")

const (
	braveOutOfQuota = `{"error":{"code":"USAGE_LIMIT_EXCEEDED","detail":"monthly quota used up"}}`
	braveResults    = `{"web":{"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","description":"What is new in Go 1.30"}]}}`
	tavilyResults   = `{"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","content":"What is new in Go 1.30"}]}`
)

func TestWebSearchPrefersBrave(t *testing.T) {
	s := websearch.Scenario(t, "with both services set up, caretz searches with Brave")
	s.Given().
		SearchProvider("brave", 200, braveResults).
		SearchProvider("tavily", 200, tavilyResults).
		Model(story.Calls("WebSearch", `{"query":"go 1.30 release notes"}`)).
		Model(story.Replies("Go 1.30 is out"))
	s.When().Ask("what is new in go 1.30?")
	s.Then().
		Succeeds().
		Saw(story.Contains("Go 1.30 Release Notes")).
		Saw(story.Contains("source=brave"))
}

func TestWebSearchFallsBackWhenBraveQuotaIsUsedUp(t *testing.T) {
	s := websearch.Scenario(t, "when Brave's quota is used up, caretz searches with Tavily")
	s.Given().
		SearchProvider("brave", 402, braveOutOfQuota).
		SearchProvider("tavily", 200, tavilyResults).
		Model(story.Calls("WebSearch", `{"query":"go 1.30 release notes"}`)).
		Model(story.Replies("Go 1.30 is out"))
	s.When().Ask("what is new in go 1.30?")
	s.Then().
		Succeeds().
		Saw(story.Contains("Go 1.30 Release Notes")).
		Saw(story.Contains("source=tavily"))
}

func TestWebSearchReportsEveryFailedService(t *testing.T) {
	s := websearch.Scenario(t, "when every service fails, the assistant is told why each one failed")
	s.Given().
		SearchProvider("brave", 402, braveOutOfQuota).
		SearchProvider("tavily", 503, `{"error":"service unavailable"}`).
		Model(story.Calls("WebSearch", `{"query":"go 1.30 release notes"}`)).
		Model(story.Replies("Web search is down right now"))
	s.When().Ask("what is new in go 1.30?")
	s.Then().
		Succeeds().
		Saw(story.Contains("all web search providers failed")).
		Saw(story.Contains("USAGE_LIMIT_EXCEEDED")).
		Saw(story.Contains("status 503")).
		Saw(story.Not(story.Contains("Go 1.30 Release Notes")))
}

func TestWebSearchStopsAtTheProfileLimit(t *testing.T) {
	s := websearch.Scenario(t, "after using the turn's search budget, caretz can still read local files")
	s.Given().
		Config(`{"profiles":{"general":{"toolConfig":{"webSearch":{"maxPerTurn":2}}}}}`).
		SearchProvider("brave", 200, braveResults).
		File("notes.txt", "Local release notes").
		Model(story.Calls("WebSearch", `{"query":"go 1.30 release notes"}`).ID("first-search")).
		Model(story.Calls("WebSearch", `{"query":"go 1.30 compatibility"}`).ID("second-search")).
		Model(story.Calls("WebSearch", `{"query":"go 1.30 migration guide"}`).ID("over-budget")).
		Model(story.Reads("notes.txt")).
		Model(story.Replies("I checked the release notes and could not verify the migration guide."))
	s.When().Ask("check the Go release, migration guide, and my local notes")
	s.Then().
		Succeeds().
		Saw(story.Contains("Local release notes")).
		LastRequest().
		ToolResult("first-search", story.Contains("Go 1.30 Release Notes")).
		ToolResult("first-search", story.Contains("[1 web search left this turn]")).
		ToolResult("second-search", story.Contains("[0 web searches left this turn]")).
		ToolResult("over-budget", story.Contains("web search limit reached (2 this turn)"))
}

func TestWebSearchRejectsNegativeProfileLimit(t *testing.T) {
	s := websearch.Scenario(t, "a negative search limit prevents caretz from starting")
	s.Given().Config(`{"profiles":{"general":{"toolConfig":{"webSearch":{"maxPerTurn":-1}}}}}`)
	s.When().Ask("hello")
	s.Then().ExitCode(2).Stderr(story.Contains("tools.webSearch.maxPerTurn must be non-negative"))
}
