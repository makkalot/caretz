# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Continuing earlier work
  As a developer
  I want to come back to an earlier conversation
  So that I don't have to explain the project again

  # Test: TestSessionsContinue (e2e/sessions_test.go)
  Scenario: I can pick up where I left off
    Given the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check in auth.go"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part"
    Then caretz finishes successfully
    And caretz's answer contains "I'll start with the token check"
    And the conversation the assistant received contains "map the authentication flow"
    And the conversation the assistant received contains "The flow starts in auth.go"

  # Test: TestSessionsContinueKnowsTodaysDate (e2e/sessions_test.go)
  Scenario: the assistant still knows today's date when I come back to a session
    Each prompt keeps the date it was sent with, and the assistant's replies carry none.
    Given the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check in auth.go"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part"
    Then caretz finishes successfully
    And the conversation the assistant received matches the pattern "^map the authentication flow\\n\\n<current_date>local: \\d{4}-\\d{2}-\\d{2} [A-Z][a-z]+day \\(UTC[+-]\\d{2}:\\d{2}\\), utc: \\d{4}-\\d{2}-\\d{2}</current_date>\\nThe flow starts in auth.go\\nnow fix the riskiest part\\n\\n<current_date>local: \\d{4}-\\d{2}-\\d{2} [A-Z][a-z]+day \\(UTC[+-]\\d{2}:\\d{2}\\), utc: \\d{4}-\\d{2}-\\d{2}</current_date>\\n$"

  # Test: TestSessionsKnowsTodaysDateAfterCompaction (e2e/sessions_test.go)
  Scenario: the assistant still knows today's date after caretz compacts the conversation
    Given the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    And the assistant replies "The token check is fixed"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" and caretz compacts the conversation
    And I continue that session with "run the tests"
    Then caretz finishes successfully
    And caretz's answer contains "The token check is fixed"
    And the conversation the assistant received matches the pattern "<summary>\\nMapped the auth flow; fixing the token check next\\n\\n<current_date>local: \\d{4}-\\d{2}-\\d{2} [A-Z][a-z]+day \\(UTC[+-]\\d{2}:\\d{2}\\), utc: \\d{4}-\\d{2}-\\d{2}</current_date>\\n</summary>"
    And the user message in the last request matches the pattern "^run the tests\\n\\n<current_date>local: \\d{4}-\\d{2}-\\d{2} [A-Z][a-z]+day \\(UTC[+-]\\d{2}:\\d{2}\\), utc: \\d{4}-\\d{2}-\\d{2}</current_date>$"
