//go:build e2e

package e2e

import (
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
