# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Working in long conversations
  As a developer
  I want caretz to keep going when a conversation outgrows the model's context window
  So that long sessions don't stop or forget what we were doing

  # Test: TestCompactionKeepsWorking (e2e/compaction_test.go)
  Scenario: caretz summarizes the conversation and keeps working
    When the conversation no longer fits, caretz replaces older messages with a summary written by the assistant. The assistant can still use its tools afterwards.
    Given the assistant replies "The flow starts in auth.go"
    And in the same reply the assistant thinks "Check whether the middleware verifies the token."
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    And the assistant writes "test_output.txt":
      """
      compaction_e2e_passed
      """
    And the assistant replies "I wrote test_output.txt"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" and caretz compacts the conversation
    And I continue that session with "write the result to test_output.txt"
    Then caretz finishes successfully
    And the conversation the assistant received contains "<summary>\nMapped the auth flow; fixing the token check next"
    And the user message in request 3 does not contain "Check whether the middleware verifies the token."
    And the assistant's prior thinking in request 3 is ""
    And the file "test_output.txt" is "compaction_e2e_passed"
    And caretz's answer contains "I wrote test_output.txt"

  # Test: TestCompactionContextWindowFromEnvironment (e2e/compaction_test.go)
  Scenario: I set the context window size from my shell
    Given my shell has CARETZ_CONTEXT_WINDOW set to "2000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part"
    Then caretz finishes successfully
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"
