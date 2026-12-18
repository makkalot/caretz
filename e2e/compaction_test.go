//go:build e2e

package e2e

import (
	"fmt"
	"slices"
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

// localServerContextWindow makes the fake model server report an n-token
// context window through /props, as llama.cpp does, and lets caretz probe for
// it: the harness otherwise passes -no-model-discovery on every run.
func localServerContextWindow(s *story.Story, n int) {
	s.LLM.ReportContextWindow(n)
	s.Env.BaseArgs = slices.DeleteFunc(s.Env.BaseArgs, func(arg string) bool {
		return arg == "-no-model-discovery"
	})
}

// shrinkBudgetsOnly sets every budget except the context window, so the
// window decides on its own whether the conversation still fits.
func shrinkBudgetsOnly(g *story.Given) *story.Given {
	return g.
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1").
		Env("CARETZ_SUMMARY_TOKENS", "100")
}

func probedServer(s *story.Story) error {
	if probes := s.LLM.Probes(); !slices.Contains(probes, "/props") {
		return fmt.Errorf("caretz never asked /props for the context window; metadata requests: %v", probes)
	}
	return nil
}

func didNotProbeServer(s *story.Story) error {
	if probes := s.LLM.Probes(); len(probes) > 0 {
		return fmt.Errorf("caretz sent model metadata requests: %v", probes)
	}
	return nil
}

func TestCompactionAtTheLocalServersContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz compacts at the context window my local server reports")
	s.Describe("My local llama.cpp server runs with a 2000-token context window and reports it as n_ctx at /props. I set no context window myself, so caretz asks the server and compacts once the conversation outgrows that window.")
	localServerContextWindow(s, 2000)
	shrinkBudgetsOnly(s.Given()).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next"))
	s.When().
		Ask("map the authentication flow").
		Continue("now fix the riskiest part", "-v")
	s.Then().
		Succeeds().
		That("caretz asked my server for its context window", probedServer).
		Stderr(story.Contains("ctx=2000 (server)")).
		Compacted().
		Stdout(story.Contains("I'll start with the token check"))
}

func TestConfiguredContextWindowBeatsTheLocalServer(t *testing.T) {
	s := compaction.Scenario(t, "my configured context window wins over the one my local server reports")
	s.Describe("My local server reports a 2000-token context window, but my config sets limit.context for the model. caretz uses my setting and never asks the server.")
	localServerContextWindow(s, 2000)
	shrinkBudgetsOnly(s.Given()).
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
		That("caretz did not ask my server for its context window", didNotProbeServer).
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestNoModelDiscoverySkipsTheContextWindowProbe(t *testing.T) {
	s := compaction.Scenario(t, "--no-model-discovery keeps caretz from probing my local server")
	s.Describe("My local server reports a 2000-token context window. With --no-model-discovery caretz sends it no metadata request and uses its 200k default instead, so the short conversation is never compacted.")
	localServerContextWindow(s, 2000)
	shrinkBudgetsOnly(s.Given()).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		Ask("map the authentication flow", "--no-model-discovery").
		Continue("now fix the riskiest part", "--no-model-discovery")
	s.Then().
		Succeeds().
		That("caretz did not ask my server for its context window", didNotProbeServer).
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}
