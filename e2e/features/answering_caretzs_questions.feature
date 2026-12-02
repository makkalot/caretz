# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Answering caretz's questions
  As a developer using caretz from my editor
  I want caretz to ask me when a decision is mine to make
  So that it builds what I chose instead of guessing

  # Test: TestQuestionsAnsweredInEditor (e2e/questions_test.go)
  Scenario: caretz asks me a question in my editor and uses my answer
    Given the assistant asks "Which storage should the cache use?" with the options "SQLite", "Files"
    And the assistant replies "I'll build the cache on SQLite."
    When I ask caretz "add a cache" from my editor and answer "SQLite"
    Then caretz finishes successfully
    And the assistant can use the "AskUser" tool
    And the question my editor showed contains "Which storage should the cache use?"
    And what the assistant saw from the question contains "Storage: SQLite"
    And caretz's answer contains "I'll build the cache on SQLite."

  # Test: TestQuestionsDismissedInEditor (e2e/questions_test.go)
  Scenario: a question I dismiss is not taken as an answer
    Given the assistant asks "Which storage should the cache use?" with the options "SQLite", "Files"
    And the assistant replies "You didn't choose, so I'll assume SQLite."
    When I ask caretz "add a cache" from my editor and dismiss the question
    Then caretz finishes successfully
    And what the assistant saw from the question contains "dismissed the questions without answering"
    And what the assistant saw from the question does not contain "The user answered"

  # Test: TestQuestionsWaitPastPermissionTimeout (e2e/questions_test.go)
  Scenario: a question waits for my answer even when permission requests time out
    --permission-timeout denies unanswered permission requests; a question is not one of them, so it waits until I answer.
    Given the assistant asks "Which storage should the cache use?" with the options "SQLite", "Files"
    And the assistant replies "I'll build the cache on plain files."
    When I ask caretz "add a cache" from my editor with `caretz acp --permission-timeout 1s` and answer "Files" after 2s
    Then caretz finishes successfully
    And what the assistant saw from the question contains "Storage: Files"
    And what the assistant saw from the question does not contain "did not answer in time"

  # Test: TestQuestionsNotAskedInPromptMode (e2e/questions_test.go)
  Scenario: caretz does not ask questions when nobody is there to answer
    With -p no one can answer, so AskUser is not offered; a model that calls it anyway is told to decide itself.
    Given the assistant asks "Which storage should the cache use?" with the options "SQLite", "Files"
    And the assistant replies "I'll assume SQLite."
    When I ask caretz "add a cache"
    Then caretz finishes successfully
    And the assistant cannot use the "AskUser" tool
    And what the assistant saw from the question contains "AskUser is unavailable"
    And caretz's answer contains "I'll assume SQLite."

  # Test: TestQuestionsDisabledForEditor (e2e/questions_test.go)
  Scenario: I can stop caretz from asking questions in my editor
    Given the assistant replies "I'll use SQLite."
    When I ask caretz "add a cache" from my editor with `caretz acp --disable-ask-user`
    Then caretz finishes successfully
    And the assistant cannot use the "AskUser" tool
    And caretz's answer contains "I'll use SQLite."
