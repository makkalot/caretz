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
		Model(story.Replies("The flow starts in auth.go"), story.Thinks("Check whether the middleware verifies the token.")).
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
		Request(3).User(story.Not(story.Contains("Check whether the middleware verifies the token."))).
		Reasoning(story.Equals("")).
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
