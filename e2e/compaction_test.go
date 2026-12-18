//go:build e2e

package e2e

import (
	"testing"

	"github.com/makkalot/caretz/e2e/story"
)

var compaction = story.NewFeature("Working in long conversations",
	"As a developer\n"+
		"I want caretz to keep going when a conversation outgrows the model's context window\n"+
		"So that long sessions don't stop or forget what we were doing")

func TestCompactionKeepsWorking(t *testing.T) {
	s := compaction.Scenario(t, "caretz summarizes the conversation and keeps working")
	s.Describe("When the conversation no longer fits, caretz replaces older messages with a summary written by the assistant. The assistant can still use its tools afterwards.")
	s.Given().
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next")).
		Model(story.Writes("test_output.txt", "compaction_e2e_passed")).
		Model(story.Replies("I wrote test_output.txt"))
	s.When().
		Ask("map the authentication flow").
		ContinueAndCompact("now fix the riskiest part").
		Continue("write the result to test_output.txt")
	s.Then().
		Succeeds().
		Conversation(story.Contains("<summary>\nMapped the auth flow; fixing the token check next")).
		File("test_output.txt", story.Equals("compaction_e2e_passed")).
		Stdout(story.Contains("I wrote test_output.txt"))
}

func TestCompactionContextWindowFromEnvironment(t *testing.T) {
	s := compaction.Scenario(t, "I set the context window size from my shell")
	s.Given().
		Env("CARETZ_CONTEXT_WINDOW", "2000").
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1").
		Env("CARETZ_SUMMARY_TOKENS", "100").
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next"))
	s.When().
		Ask("map the authentication flow").
		Continue("now fix the riskiest part")
	s.Then().
		Succeeds().
		Compacted().
		Stdout(story.Contains("I'll start with the token check"))
}

// shrinkBudgetsOnly sets every budget except the context window, so the
// window decides on its own whether the conversation still fits.
func shrinkBudgetsOnly(g *story.Given) *story.Given {
	return g.
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1").
		Env("CARETZ_SUMMARY_TOKENS", "100")
}

func TestCompactionAtTheLocalServersContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz compacts at the context window my local server reports")
	s.Describe("My local llama.cpp server runs with a 2000-token context window and reports it as n_ctx at /props. I set no context window myself, so caretz asks the server and compacts once the conversation outgrows that window.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next"))
	s.When().
		Ask("map the authentication flow").
		Continue("now fix the riskiest part", "-v")
	s.Then().
		Succeeds().
		AskedServerForContextWindow().
		Stderr(story.Contains("ctx=2000 (server)")).
		Compacted().
		Stdout(story.Contains("I'll start with the token check"))
}

func TestConfiguredContextWindowBeatsTheLocalServer(t *testing.T) {
	s := compaction.Scenario(t, "my configured context window wins over the one my local server reports")
	s.Describe("My local server reports a 2000-token context window, but my config sets limit.context for the model. caretz uses my setting and never asks the server.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Config(`{
  "provider": {
    "local": {
      "options": {"baseURL": "http://127.0.0.1:1/v1"},
      "models": {"fake-model": {"limit": {"context": 1000000}}}
    }
  }
}`).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		Ask("map the authentication flow", "-model", "local/fake-model").
		Continue("now fix the riskiest part", "-model", "local/fake-model")
	s.Then().
		Succeeds().
		DidNotAskServerForContextWindow().
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestNoModelDiscoverySkipsTheContextWindowProbe(t *testing.T) {
	s := compaction.Scenario(t, "--no-model-discovery keeps caretz from probing my local server")
	s.Describe("My local server reports a 2000-token context window. With --no-model-discovery caretz sends it no metadata request and uses its 200k default instead, so the short conversation is never compacted.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		Ask("map the authentication flow", "--no-model-discovery").
		Continue("now fix the riskiest part", "--no-model-discovery")
	s.Then().
		Succeeds().
		DidNotAskServerForContextWindow().
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestContextSizeErrorTeachesCaretzTheWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz remembers the context window from my local server's context-size error")
	s.Describe("My local server does not report its context window, so caretz starts with its 200k default. When the server rejects a request for exceeding its 2000-token window, caretz remembers that limit, and my next sessions compact once the conversation outgrows it.")
	shrinkBudgetsOnly(s.Given().ServerReportsNoContextWindow()).
		Model(story.ExceedsContextWindow(2000)).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next"))
	s.When().
		Ask("summarize every file in the repository").
		Ask("map the authentication flow").
		Continue("now fix the riskiest part", "-v")
	s.Then().
		Succeeds().
		Stderr(story.Contains("ctx=2000 (server)")).
		Compacted().
		Stdout(story.Contains("I'll start with the token check"))
}

func TestModelsRefreshPicksUpANewContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz models --refresh picks up my local server's new context window")
	s.Describe("caretz remembers my local server's context window for a few minutes so it doesn't ask on every run. After I restart the server with a smaller window, caretz models --refresh asks again, so my next run uses the new window right away.")
	s.Given().
		ServerReportsContextWindow(4000).
		Config(`{
  "provider": {
    "local": {"options": {"baseURL": "$MODEL_SERVER"}}
  }
}`).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		Ask("map the authentication flow", "-v").
		ServerRestartsWith(2000).
		ConfigCommand("models", "--refresh").
		Ask("now fix the riskiest part", "-v")
	s.Then().
		Succeeds().
		Stderr(story.Contains("ctx=2000 (server)")).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestModelsSlashCommandShowsTheContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "/models shows the context window caretz uses and where it came from")
	s.Describe("I want to know which context window caretz compacts at. /models prints it with its source: my config, my local server, or caretz's fallback.")
	s.Given().ServerReportsContextWindow(2000)
	s.When().Ask("/models")
	s.Then().
		Succeeds().
		RequestCount(0).
		Stdout(story.Contains("context window 2000 tokens (server)"))
}
