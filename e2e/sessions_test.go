//go:build e2e

package e2e

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/makkalot/caretz/e2e/story"
	"github.com/makkalot/caretz/lib/eventing"
	"github.com/makkalot/caretz/lib/eventstore"
	"github.com/makkalot/caretz/lib/llm"
	"github.com/makkalot/caretz/lib/types"
)

var sessions = story.NewFeature("Continuing earlier work",
	"As a developer\n"+
		"I want to come back to an earlier conversation\n"+
		"So that I don't have to explain the project again")

func TestSessionsContinue(t *testing.T) {
	s := sessions.Scenario(t, "I can pick up where I left off")
	s.Given().
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check in auth.go"))
	s.When().
		Ask("map the authentication flow").
		Continue("now fix the riskiest part")
	s.Then().
		Succeeds().
		Stdout(story.Contains("I'll start with the token check")).
		Conversation(story.Contains("map the authentication flow")).
		Conversation(story.Contains("The flow starts in auth.go"))
}

func TestSessionsContinueKnowsTodaysDate(t *testing.T) {
	s := sessions.Scenario(t, "the assistant still knows today's date when I come back to a session")
	s.Describe("Each prompt keeps the date it was sent with, and the assistant's replies carry none.")
	s.Given().
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check in auth.go"))
	s.When().
		Ask("map the authentication flow").
		Continue("now fix the riskiest part")
	s.Then().
		Succeeds().
		Conversation(story.Matches(`^map the authentication flow\n\n` + dateStamp + `\n` +
			`The flow starts in auth.go\n` +
			`now fix the riskiest part\n\n` + dateStamp + `\n$`))
}

func TestSessionsKnowsTodaysDateAfterCompaction(t *testing.T) {
	s := sessions.Scenario(t, "the assistant still knows today's date after caretz compacts the conversation")
	s.Given().
		Model(story.Replies("The flow starts in auth.go")).
		Model(story.Replies("I'll start with the token check")).
		Model(story.Summarizes("Mapped the auth flow; fixing the token check next")).
		Model(story.Replies("The token check is fixed"))
	s.When().
		Ask("map the authentication flow").
		ContinueAndCompact("now fix the riskiest part").
		Continue("run the tests")
	s.Then().
		Succeeds().
		Stdout(story.Contains("The token check is fixed")).
		Conversation(story.Matches(`<summary>\nMapped the auth flow; fixing the token check next\n\n` + dateStamp + `\n</summary>`)).
		LastRequest().User(story.Matches(`^run the tests\n\n` + dateStamp + `$`))
}

func TestSessionsResumeCompactedLegacyHistory(t *testing.T) {
	const id = "legacy-compacted"
	s := sessions.Scenario(t, "I can resume a compacted session saved by an older version")
	s.Describe("The saved context has an unknown event before the earlier summary and an obsolete tool-batch prompt after the latest summary.")
	summary := func(content string) *types.Event {
		return eventing.NewLLMAgentSummaryResponse(id, id, 1,
			llm.Message{Role: llm.RoleAssistant, Content: content}, llm.Usage{}, 0)
	}
	seedSessionContext(t, s.Env.ConfigRoot, id,
		legacyContextEvent(id, "OldUnknownEvent.Created"),
		summary("Earlier summary"),
		summary("The token check is fixed"),
		legacyContextEvent(id, "ToolBatchSummaryPrompt.Created"),
		eventing.NewLLMUserMessage(id, id, 2, llm.Message{Role: llm.RoleUser, Content: "Check the integration tag"}),
		eventing.NewLLMAgentResponse(id, id, 2,
			llm.Message{Role: llm.RoleAssistant, Content: "Use the integration tag"}, llm.Usage{}, 0),
	)
	s.Given().Model(story.Replies("I'll run the integration tests"))
	s.When().Continue("run the tests")
	s.Then().Succeeds().
		Stdout(story.Contains("I'll run the integration tests")).
		Conversation(story.Contains("<summary>\nThe token check is fixed\n</summary>")).
		Conversation(story.Contains("Check the integration tag\nUse the integration tag")).
		Conversation(story.Not(story.Contains("Earlier summary"))).
		RequestCount(1)
}

func TestSessionsRepairInterruptedLegacyHistory(t *testing.T) {
	const id = "legacy-interrupted"
	s := sessions.Scenario(t, "I can repair and continue an interrupted session saved by an older version")
	s.Describe("The saved context ends with an unfinished tool call and contains an obsolete tool-batch prompt.")
	seedSessionContext(t, s.Env.ConfigRoot, id,
		eventing.NewLLMUserMessage(id, id, 1, llm.Message{Role: llm.RoleUser, Content: "Find the test tag"}),
		eventing.NewLLMAgentMessage(id, id, 1, llm.Message{
			Role:      llm.RoleAssistant,
			ToolCalls: []llm.ToolCall{{ID: "legacy-read", Name: "Read", Arguments: `{"file_path":"notes.txt"}`}},
		}, llm.Usage{}, 0),
		legacyContextEvent(id, "ToolBatchSummaryPrompt.Created"),
	)
	s.Given().Model(story.Replies("I'll retry the lookup"))
	s.When().Continue("continue")
	s.Then().ExitCode(1).
		Stderr(story.Contains("caretz session repair " + id)).
		RequestCount(0)
	s.When().Repair()
	s.Then().Stdout(story.Contains("Repaired session cli/" + id))
	s.When().Continue("continue")
	s.Then().Succeeds().
		Stdout(story.Contains("I'll retry the lookup")).
		Conversation(story.Contains("Find the test tag")).
		Conversation(story.Contains(eventing.InterruptedToolResultMessage)).
		Conversation(story.Contains(eventing.InterruptedDuringToolsMessage)).
		RequestCount(1)
}

func legacyContextEvent(id, eventType string) *types.Event {
	return types.NewEvent(types.NewOriginator(id, 0), eventType, "{}")
}

func seedSessionContext(t *testing.T, configRoot, id string, events ...*types.Event) {
	t.Helper()
	store, err := eventstore.NewFileMemoryStore(filepath.Join(configRoot, "sessions", "cli", id, "context.jsonpl"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Cleanup(); err != nil {
			t.Error(err)
		}
	})
	for i, event := range events {
		event.Originator.Version = uint64(i + 1)
		if err := store.Append(event); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionsReplayReasoningForTheCurrentTurn(t *testing.T) {
	s := sessions.Scenario(t, "the assistant keeps thinking across a tool call and starts fresh for my follow-up")
	s.Given().
		File("notes.txt", "Use the integration tag").
		Model(story.Thinks("  Check the project notes.\n"), story.Reads("notes.txt")).
		Model(story.Replies("Use the integration tag"), story.Thinks("I found the tag.")).
		Model(story.Replies("I'll check the integration tests"))
	s.When().
		Ask("find the test tag").
		Continue("check the tests")
	s.Then().Succeeds().
		Saw(story.Contains("Use the integration tag")).
		Request(2).Reasoning(story.Equals("  Check the project notes.\n")).
		LastRequest().Reasoning(story.Equals(""))
}

func TestSessionsReplayReasoningAfterIStopAndContinue(t *testing.T) {
	s := sessions.Scenario(t, "the assistant keeps its thinking when I stop it and type continue")
	s.Describe("Typing a message after stopping a turn carries on that turn, so the assistant's thinking from before the stop is sent back with it.")
	s.Given().
		File("notes.txt", "Use the integration tag").
		Model(story.Thinks("Check the project notes."), story.Reads("notes.txt")).
		Model(story.StillWorking()).
		Model(story.Replies("The tag is integration"))
	s.When().
		AskAndKill("find the test tag").
		Repair().
		Continue("continue")
	s.Then().Succeeds().
		Stdout(story.Contains("The tag is integration")).
		LastRequest().Reasoning(story.Equals("Check the project notes."))
}

func TestSessionsReplayReasoningAcrossResume(t *testing.T) {
	s := sessions.Scenario(t, "the assistant can keep thinking across a resume on the same model")
	s.Given().
		Config(`{
  "provider": {
    "gpu": {
      "local": true,
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {
        "qwen": {"reasoningReplay": "all"},
        "other": {"reasoningReplay": "all"}
      }
    }
  }
}`).
		Model(story.Thinks("Keep the API compatible."), story.Replies("I checked the API")).
		Model(story.Replies("I kept the same API")).
		Model(story.Replies("I'll confirm the change"))
	s.When().
		Ask("check the API", "--model", "gpu/qwen").
		Continue("implement the change", "--model", "gpu/qwen").
		Continue("check the change", "--model", "gpu/other")
	s.Then().Succeeds().
		Request(2).Reasoning(story.Equals("Keep the API compatible.")).
		LastRequest().Reasoning(story.Equals("")).
		That("the local Qwen model receives preserve_thinking", func(s *story.Story) error {
			got := s.LLM.Request(0).ChatTemplateKwargs["preserve_thinking"]
			if string(got) != "true" {
				return fmt.Errorf("preserve_thinking = %s, want true", got)
			}
			return nil
		})
}

func TestSessionsReplayResponsesReasoningForTheCurrentTurn(t *testing.T) {
	s := sessions.Scenario(t, "the assistant uses encrypted thinking during a tool loop and starts fresh on resume")
	replayResponsesReasoning(s, "current-turn", "")
}

func TestSessionsReplayResponsesReasoningAcrossResume(t *testing.T) {
	s := sessions.Scenario(t, "the assistant can keep encrypted thinking across tool use and session resume")
	replayResponsesReasoning(s, "all", "encrypted-notes")
}

func replayResponsesReasoning(s *story.Story, mode, resumed string) {
	s.Given().
		File("notes.txt", "Use the integration tag.").
		Config(fmt.Sprintf(`{
  "provider": {
    "mock": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"test": {"protocol": "responses", "reasoningReplay": %q}}
    }
  }
}`, mode)).
		Model(story.Thinks("encrypted-notes"), story.Reads("notes.txt")).
		Model(story.Replies("Use the integration tag")).
		Model(story.Replies("I'll check the integration tests"))
	s.When().
		Ask("find the test tag", "--model", "mock/test").
		Continue("check the tests", "--model", "mock/test")
	s.Then().Succeeds().
		Saw(story.Contains("Use the integration tag.")).
		Request(2).EncryptedReasoning(story.Equals("encrypted-notes")).
		LastRequest().EncryptedReasoning(story.Equals(resumed))
}

func TestSessionsRejectInvalidReasoningReplay(t *testing.T) {
	s := sessions.Scenario(t, "caretz reports an invalid reasoning replay setting before asking the assistant")
	s.Given().Config(`{
  "provider": {
    "gpu": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"model": {"reasoningReplay": "always"}}
    }
  }
}`)
	s.When().Ask("check the API", "--model", "gpu/model")
	s.Then().ExitCode(1).
		Stderr(story.Contains("reasoningReplay must be one of off, current-turn or all")).
		RequestCount(0)
}

func TestSessionsDisableReasoningReplay(t *testing.T) {
	s := sessions.Scenario(t, "the assistant receives the tool result with reasoning replay off")
	s.Given().
		Config(`{
  "provider": {
    "gpu": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"model": {"reasoningReplay": "off"}}
    }
  }
}`).
		File("notes.txt", "Use the integration tag").
		Model(story.Thinks("Check the project notes."), story.Reads("notes.txt")).
		Model(story.Replies("Use the integration tag"))
	s.When().Ask("find the test tag", "--model", "gpu/model")
	s.Then().Succeeds().
		RequestCount(2).
		Saw(story.Contains("Use the integration tag")).
		Request(2).Reasoning(story.Equals(""))
}

func TestSessionsRejectNonPositiveReasoningReplayBudget(t *testing.T) {
	s := sessions.Scenario(t, "caretz reports a zero reasoning replay budget before asking the assistant")
	s.Given().Config(`{
  "provider": {
    "gpu": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"model": {"reasoningReplayBudget": 0}}
    }
  }
}`)
	s.When().Ask("check the API", "--model", "gpu/model")
	s.Then().ExitCode(1).
		Stderr(story.Contains("reasoningReplayBudget must be positive")).
		RequestCount(0)
}

func TestSessionsRejectDeepSeekReasoningReplayBudgetWithAll(t *testing.T) {
	s := sessions.Scenario(t, "caretz reports that DeepSeek with all replay cannot use a reasoning replay budget")
	s.Given().Config(`{
  "provider": {
    "gpu": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"deepseek": {"reasoningReplay": "all", "reasoningReplayBudget": 12}}
    }
  }
}`)
	s.When().Ask("check the API", "--model", "gpu/deepseek")
	s.Then().ExitCode(1).
		Stderr(story.Contains("reasoningReplayBudget cannot be used with DeepSeek reasoningReplay all")).
		RequestCount(0)
}

func TestSessionsTrimReasoningOverBudget(t *testing.T) {
	s := sessions.Scenario(t, "caretz drops older thinking when tool steps exceed the reasoning replay budget")
	const first, second, newest = "Read API.", "Read the tests.", "Compare the files."
	s.Given().
		Config(`{
  "provider": {
    "gpu": {
      "options": {"baseURL": "$MODEL_ENDPOINT"},
      "models": {"model": {"reasoningReplay": "current-turn", "reasoningReplayBudget": 12}}
    }
  }
}`).
		File("api.txt", "Use the integration tag").
		File("tests.txt", "The integration tests use the same tag").
		Model(story.Thinks(first), story.Reads("api.txt")).
		Model(story.Thinks(second), story.Reads("tests.txt")).
		Model(story.Thinks(newest), story.Reads("api.txt")).
		Model(story.Replies("The files agree on the integration tag"))
	s.When().Ask("compare the API and test notes", "--model", "gpu/model")
	s.Then().Succeeds().
		RequestCount(4).
		Request(2).Reasoning(story.Equals(first)).
		Request(3).Reasoning(story.Equals(first + second)).
		Request(4).Reasoning(story.Equals(newest))
}
