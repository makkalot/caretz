//go:build e2e

package e2e

import (
	"fmt"
	"strings"
	"testing"

	"github.com/makkalot/caretz/e2e/fakellm"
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

// longTaskWindow gives the assistant a context window that a handful of
// large file reads outgrow, so caretz compacts in the middle of a task.
func longTaskWindow(g *story.Given, parts int) *story.Given {
	g.Env("CARETZ_CONTEXT_WINDOW", "6000").
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1").
		Env("CARETZ_SUMMARY_TOKENS", "100")
	for i := 1; i <= parts; i++ {
		g.LargeFile(fmt.Sprintf("auth/part%d.go", i), fmt.Sprintf("part %d ", i), 400)
	}
	return g
}

// readsParts scripts the assistant thinking about and reading parts from..to.
func readsParts(g *story.Given, from, to int) *story.Given {
	for i := from; i <= to; i++ {
		g.Model(story.Thinks(fmt.Sprintf("Check part %d.", i)), story.Reads(fmt.Sprintf("auth/part%d.go", i)))
	}
	return g
}

func TestCompactionLongTaskKeepsRequestAndEarlierWork(t *testing.T) {
	s := compaction.Scenario(t, "a long task keeps my request and our earlier work when caretz compacts mid-task")
	s.Describe("When one task outgrows the context window, caretz writes one summary of our earlier turn and the task's older steps. My request stays, and the newest step keeps its thinking.")
	g := longTaskWindow(s.Given(), 6).
		Model(story.Replies("Last time we mapped the auth flow"))
	readsParts(g, 1, 6).
		Model(story.Summarizes("Mapped the auth flow earlier; fixing the token check, read parts 1-5")).
		Model(story.Replies("Fixed the token check"))
	s.When().
		Ask("what did we do last time").
		Continue("now fix the token check")
	s.Then().
		Succeeds().
		Stdout(story.Contains("Fixed the token check")).
		That("caretz summarizes our earlier turn and the task's older steps in one request", func(s *story.Story) error {
			if err := summaryPromptContains(s, 1, "[Assistant]: Last time we mapped the auth flow", `auth/part1.go`); err != nil {
				return err
			}
			if err := summaryPromptContains(s, 2); err == nil {
				return fmt.Errorf("caretz asked for more than one summary")
			}
			return nil
		}).
		LastRequest().Reasoning(story.Equals("Check part 6.")).
		Conversation(story.Contains("now fix the token check")).
		Conversation(story.Contains("<summary>\nMapped the auth flow earlier; fixing the token check, read parts 1-5")).
		Conversation(story.Not(story.Contains("Last time we mapped the auth flow"))).
		Conversation(story.Not(story.Contains("part 1 part 1")))
}

func TestCompactionRepeatedlyInOneLongTask(t *testing.T) {
	s := compaction.Scenario(t, "caretz compacts one long task again and again without losing work")
	s.Describe("After a short earlier turn, one task outgrows the context window three times. Every compaction shrinks the context, keeps my request, and summarizes the steps it replaces, building on the summary before. No step is dropped without a summary, and none is kept word for word after it has been summarized.")
	g := longTaskWindow(s.Given(), 16).
		Model(story.Replies("Last time we mapped the auth flow"))
	readsParts(g, 1, 6).
		Model(story.Summarizes("Mapped the auth flow earlier; fixing the token check, read parts 1-5"))
	readsParts(g, 7, 11).
		Model(story.Summarizes("Fixing the token check; read parts 1-10"))
	readsParts(g, 12, 16).
		Model(story.Summarizes("Fixing the token check; read parts 1-15")).
		Model(story.Replies("Fixed the token check"))
	s.When().
		Ask("what did we do last time").
		Continue("now fix the token check")
	s.Then().
		That("caretz asked for three summaries, each building on the one before", func(s *story.Story) error {
			if err := summaryPromptContains(s, 3); err != nil {
				return err
			}
			for n, previous := range []string{"Mapped the auth flow earlier; fixing the token check, read parts 1-5", "Fixing the token check; read parts 1-10"} {
				if err := summaryPromptContains(s, n+2, "<previous-summary>\n"+previous); err != nil {
					return err
				}
			}
			return nil
		}).
		That("every request after a compaction still has my request", func(s *story.Story) error {
			return eachRequestAfterCompaction(s, func(req fakellm.Request) error {
				for _, msg := range req.Messages {
					if msg.Role == "user" && strings.HasPrefix(msg.Content, "now fix the token check") {
						return nil
					}
				}
				return fmt.Errorf("my request is missing")
			})
		}).
		That("each compaction shrinks the context", func(s *story.Story) error {
			return compactionsShrinkContext(s)
		}).
		That("every step caretz stops sending was summarized first, and no summarized step is still sent", func(s *story.Story) error {
			return stepsSummarizedBeforeDropped(s, 16)
		}).
		Succeeds().
		Stdout(story.Contains("Fixed the token check")).
		LastRequest().Reasoning(story.Equals("Check part 16.")).
		Conversation(story.Contains("<summary>\nFixing the token check; read parts 1-15"))
}

// partText is a run of the content readsParts gives auth/part<n>.go; it does
// not occur in any other part.
func partText(n int) string { return fmt.Sprintf("part %d part %d ", n, n) }

func requestText(req fakellm.Request) string {
	var b strings.Builder
	for _, msg := range req.Messages {
		b.WriteString(msg.Content + "\n")
	}
	return b.String()
}

// eachRequestAfterCompaction runs check on every assistant request sent after
// the first summary request.
func eachRequestAfterCompaction(s *story.Story, check func(fakellm.Request) error) error {
	compacted := false
	for i, req := range s.LLM.Requests() {
		if req.IsSummaryRequest() {
			compacted = true
			continue
		}
		if compacted {
			if err := check(req); err != nil {
				return fmt.Errorf("request %d: %w", i+1, err)
			}
		}
	}
	return nil
}

// shrinkBudgetsOnly sets every budget except the context window, so the
// window decides on its own whether the conversation still fits.
func shrinkBudgetsOnly(g *story.Given) *story.Given {
	return g.
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1").
		Env("CARETZ_SUMMARY_TOKENS", "100")
}

// compactionsShrinkContext fails unless the assistant request after each run
// of summary requests is smaller than the one before it.
func compactionsShrinkContext(s *story.Story) error {
	reqs := s.LLM.Requests()
	before := -1
	for i := 0; i < len(reqs); i++ {
		if !reqs[i].IsSummaryRequest() {
			before = i
			continue
		}
		for i < len(reqs) && reqs[i].IsSummaryRequest() {
			i++
		}
		if before < 0 || i >= len(reqs) {
			return fmt.Errorf("no request around the compaction at request %d", i)
		}
		if got, was := len(requestText(reqs[i])), len(requestText(reqs[before])); got >= was {
			return fmt.Errorf("request %d has %d characters after compacting, request %d had %d", i+1, got, before+1, was)
		}
		before = i
	}
	return nil
}

// stepsSummarizedBeforeDropped checks parts 1..parts across the run: a part's
// content may leave the requests only after a summary request has included
// its Read call, and may not come back after that.
func stepsSummarizedBeforeDropped(s *story.Story, parts int) error {
	summarized := map[int]bool{}
	sent := map[int]bool{}
	for i, req := range s.LLM.Requests() {
		text := requestText(req)
		if req.IsSummaryRequest() {
			for n := 1; n <= parts; n++ {
				if strings.Contains(text, fmt.Sprintf(`auth/part%d.go`, n)) {
					summarized[n] = true
				}
			}
			continue
		}
		for n := 1; n <= parts; n++ {
			has := strings.Contains(text, partText(n))
			switch {
			case has && summarized[n]:
				return fmt.Errorf("request %d still sends part %d after it was summarized", i+1, n)
			case !has && sent[n] && !summarized[n]:
				return fmt.Errorf("request %d dropped part %d without summarizing it", i+1, n)
			}
			sent[n] = sent[n] || has
		}
	}
	return nil
}

func TestCompactionAlsoCutsALongTaskWhenEarlierTurnsWereEnough(t *testing.T) {
	s := compaction.Scenario(t, "caretz also summarizes a long task when folding in earlier turns would only buy a few steps")
	s.Describe("A big earlier turn and a long task fill the window. Summarizing the earlier turn alone would get under the limit, but the task is already longer than the recent history caretz keeps, so the window would fill again within a few steps. caretz writes one summary of the earlier turn and the task's older steps.")
	g := s.Given().
		Env("CARETZ_CONTEXT_WINDOW", "6000").
		Env("CARETZ_RESERVED_TOKENS", "100").
		Env("CARETZ_KEEP_RECENT_TOKENS", "1000").
		Env("CARETZ_SUMMARY_TOKENS", "100").
		LargeFile("notes/history.md", "history ", 1200)
	for i := 1; i <= 4; i++ {
		g.LargeFile(fmt.Sprintf("auth/part%d.go", i), fmt.Sprintf("part %d ", i), 400)
	}
	g.Model(story.Reads("notes/history.md")).
		Model(story.Replies("Last time we mapped the auth flow"))
	readsParts(g, 1, 4).
		Model(story.Summarizes("Mapped the auth flow earlier; fixing the token check, read the first parts")).
		Model(story.Replies("Fixed the token check"))
	s.When().
		Ask("what did we do last time").
		Continue("now fix the token check")
	s.Then().
		That("caretz summarizes the earlier turn and the task's older steps in one request", func(s *story.Story) error {
			if err := summaryPromptContains(s, 1, `notes/history.md`, `auth/part1.go`); err != nil {
				return err
			}
			if err := summaryPromptContains(s, 2); err == nil {
				return fmt.Errorf("caretz asked for more than one summary")
			}
			return nil
		}).
		That("each compaction shrinks the context", compactionsShrinkContext).
		That("every step caretz stops sending was summarized first, and no summarized step is still sent", func(s *story.Story) error {
			return stepsSummarizedBeforeDropped(s, 4)
		}).
		Succeeds().
		Stdout(story.Contains("Fixed the token check")).
		Conversation(story.Contains("now fix the token check")).
		Conversation(story.Not(story.Contains("history history")))
}

func TestCompactionKeepsTheGoalAfterIStopAndContinue(t *testing.T) {
	s := compaction.Scenario(t, "the task's goal survives compaction after I stop caretz and type continue")
	s.Describe("I stop a long task and type \"continue\", and the task keeps growing. Each summary builds on the one before, so my original request is never reduced to the word \"continue\".")
	g := longTaskWindow(s.Given(), 12)
	readsParts(g, 1, 6).
		Model(story.Summarizes("Fixing the token check; read parts 1-5")).
		Model(story.StillWorking())
	readsParts(g, 7, 11).
		Model(story.Summarizes("Fixing the token check; read parts 1-10"))
	readsParts(g, 12, 12).
		Model(story.Replies("Fixed the token check"))
	s.When().
		AskAndKill("now fix the token check").
		Repair().
		Continue("continue")
	s.Then().
		Succeeds().
		Stdout(story.Contains("Fixed the token check")).
		That("after I continue, one summary carries my original request, the earlier summary, and the continued task's older steps", func(s *story.Story) error {
			return summaryPromptContains(s, 2, "[User]: now fix the token check", "<previous-summary>\nFixing the token check; read parts 1-5", `auth/part7.go`)
		}).
		LastRequest().Reasoning(story.Equals("Check part 11.Check part 12.")).
		Conversation(story.Contains("continue")).
		Conversation(story.Contains("<summary>\nFixing the token check; read parts 1-10")).
		Conversation(story.Not(story.Contains("part 1 part 1"))).
		Conversation(story.Not(story.Contains("part 10 part 10")))
}

// summaryPromptContains fails unless the n-th request caretz sent to have the
// conversation summarized, counting from 1, contains every want.
func summaryPromptContains(s *story.Story, n int, want ...string) error {
	var prompts []string
	for _, req := range s.LLM.Requests() {
		if req.IsSummaryRequest() {
			prompts = append(prompts, req.LastUserMessage().Content)
		}
	}
	if len(prompts) < n {
		return fmt.Errorf("caretz asked for %d summaries, want at least %d", len(prompts), n)
	}
	for _, w := range want {
		if !strings.Contains(prompts[n-1], w) {
			return fmt.Errorf("summary request %d lacks %q:\n%s", n, w, prompts[n-1])
		}
	}
	return nil
}

func TestCompactionAtTheLocalServersContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz compacts at the context window my local server reports")
	s.Describe("My local llama.cpp server runs with a 2000-token context window and reports it as n_ctx at /props. I run caretz models --refresh to cache that window, and caretz compacts once the conversation outgrows it.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Config(`{"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}`).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next"))
	s.When().
		ConfigCommand("models", "--refresh").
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
	s.Describe("I refresh the cache from my local server, which reports a 2000-token context window. My configured limit.context of 1000000 still takes precedence.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Config(`{
  "provider": {
    "local": {
      "options": {"baseURL": "$MODEL_SERVER"},
      "models": {"fake-model": {"limit": {"context": 1000000}}}
    }
  }
}`).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		ConfigCommand("models", "--refresh").
		Ask("map the authentication flow", "-model", "local/fake-model").
		Continue("now fix the riskiest part", "-model", "local/fake-model", "-v")
	s.Then().
		Succeeds().
		AskedServerForContextWindow().
		Stderr(story.Contains("ctx=1000000 (config)")).
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestNoModelDiscoveryIgnoresCachedContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "--no-model-discovery ignores my local server's cached context window")
	s.Describe("I refresh the cache from my local server, which reports a 2000-token context window. With --no-model-discovery, caretz uses its 200000-token fallback and the conversation fits without compaction.")
	shrinkBudgetsOnly(s.Given().ServerReportsContextWindow(2000)).
		Config(`{"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}`).
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check"))
	s.When().
		ConfigCommand("models", "--refresh").
		Ask("map the authentication flow", "--no-model-discovery").
		Continue("now fix the riskiest part", "--no-model-discovery", "-v")
	s.Then().
		Succeeds().
		AskedServerForContextWindow().
		Stderr(story.Contains("ctx=200000 (fallback)")).
		RequestCount(2).
		Stdout(story.Contains("I'll start with the token check"))
}

func TestContextSizeErrorTeachesCaretzTheWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz remembers the context window from my local server's context-size error")
	s.Describe("I have no cached context window, so caretz starts with its 200k default. When the server rejects a request for exceeding its 2000-token window, caretz remembers that limit, and my next sessions compact once the conversation outgrows it.")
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
		DidNotAskServerForContextWindow().
		Compacted().
		Stdout(story.Contains("I'll start with the token check"))
}

func TestModelsRefreshPicksUpANewContextWindow(t *testing.T) {
	s := compaction.Scenario(t, "caretz models --refresh picks up my local server's new context window")
	s.Describe("caretz keeps using my local server's cached context window between refreshes. After I restart the server with a smaller window, caretz models --refresh asks again, so my next run uses the new window right away.")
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
		ConfigCommand("models", "--refresh").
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
	s.Given().ServerReportsContextWindow(2000).
		Config(`{"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}`)
	s.When().ConfigCommand("models", "--refresh").Ask("/models")
	s.Then().
		Succeeds().
		RequestCount(0).
		Stdout(story.Contains("context window 2000 tokens (server)"))
}
