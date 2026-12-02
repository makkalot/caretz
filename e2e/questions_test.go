//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/makkalot/caretz/e2e/story"
)

var questions = story.NewFeature("Answering caretz's questions",
	"As a developer using caretz from my editor\n"+
		"I want caretz to ask me when a decision is mine to make\n"+
		"So that it builds what I chose instead of guessing")

func TestQuestionsAnsweredInEditor(t *testing.T) {
	s := questions.Scenario(t, "caretz asks me a question in my editor and uses my answer")
	s.Given().
		Model(story.Asks("Storage", "Which storage should the cache use?", "SQLite", "Files")).
		Model(story.Replies("I'll build the cache on SQLite."))
	s.When().AskFromEditorAndAnswer("add a cache", story.Choose("SQLite"))
	s.Then().
		Succeeds().
		CanUse("AskUser").
		EditorAsked(story.Contains("Which storage should the cache use?")).
		Saw(story.Contains("Storage: SQLite")).
		Stdout(story.Contains("I'll build the cache on SQLite."))
}

func TestQuestionsDismissedInEditor(t *testing.T) {
	s := questions.Scenario(t, "a question I dismiss is not taken as an answer")
	s.Given().
		Model(story.Asks("Storage", "Which storage should the cache use?", "SQLite", "Files")).
		Model(story.Replies("You didn't choose, so I'll assume SQLite."))
	s.When().AskFromEditorAndAnswer("add a cache", story.Dismiss())
	s.Then().
		Succeeds().
		Saw(story.Contains("dismissed the questions without answering")).
		Saw(story.Not(story.Contains("The user answered")))
}

func TestQuestionsWaitPastPermissionTimeout(t *testing.T) {
	s := questions.Scenario(t, "a question waits for my answer even when permission requests time out")
	s.Describe("--permission-timeout denies unanswered permission requests; a question is not one of them, so it waits until I answer.")
	s.Given().
		Model(story.Asks("Storage", "Which storage should the cache use?", "SQLite", "Files")).
		Model(story.Replies("I'll build the cache on plain files."))
	s.When().AskFromEditorAndAnswer("add a cache", story.Choose("Files").After(2*time.Second), "--permission-timeout", "1s")
	s.Then().
		Succeeds().
		Saw(story.Contains("Storage: Files")).
		Saw(story.Not(story.Contains("did not answer in time")))
}

func TestQuestionsNotAskedInPromptMode(t *testing.T) {
	s := questions.Scenario(t, "caretz does not ask questions when nobody is there to answer")
	s.Describe("With -p no one can answer, so AskUser is not offered; a model that calls it anyway is told to decide itself.")
	s.Given().
		Model(story.Asks("Storage", "Which storage should the cache use?", "SQLite", "Files")).
		Model(story.Replies("I'll assume SQLite."))
	s.When().Ask("add a cache")
	s.Then().
		Succeeds().
		CannotUse("AskUser").
		Saw(story.Contains("AskUser is unavailable")).
		Stdout(story.Contains("I'll assume SQLite."))
}

func TestQuestionsDisabledForEditor(t *testing.T) {
	s := questions.Scenario(t, "I can stop caretz from asking questions in my editor")
	s.Given().Model(story.Replies("I'll use SQLite."))
	s.When().AskFromEditor("add a cache", "--disable-ask-user")
	s.Then().
		Succeeds().
		CannotUse("AskUser").
		Stdout(story.Contains("I'll use SQLite."))
}
