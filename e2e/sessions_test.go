//go:build e2e

package e2e

import (
	"fmt"
	"testing"

	"github.com/makkalot/caretz/e2e/story"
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
