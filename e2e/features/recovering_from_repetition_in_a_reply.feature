# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Recovering from repetition in a reply
  As a developer
  I want caretz to cut looping replies
  So that the assistant can finish the current step

  # Test: TestRepetitionFixedByNote (e2e/repetition_test.go)
  Scenario: a temporary note gets the assistant back on track
    Given the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    And the assistant writes "result.txt":
      """
      done
      """
    And the assistant replies "The result is ready"
    When I ask caretz "write the result"
    Then caretz finishes successfully
    And caretz contacted the assistant 3 times
    And caretz's answer contains "The result is ready"
    And caretz's error output contains "[loop-guard] repetition detected (reasoning), retrying with a recovery note"
    And the file "result.txt" contains "done"
    And the session recorded a "LoopGuard.Repetition" event
    And the retry appends the note to the last message and preserves the earlier messages
    And the next step carries neither the note nor the cut reply
    And the session history does not contain "I should inspect the same configuration again. "
    And the session history does not contain "[caretz] Your last reply was cut off because it kept repeating itself. Don't restart the analysis. Pick the next step and do it now."

  # Test: TestRepetitionFixedWithThinkingOff (e2e/repetition_test.go)
  Scenario: caretz turns thinking off for one retry
    Given my caretz config is:
      """
      {
        "provider": {
          "local": {
            "options": {"baseURL": "http://localhost:8000/v1"},
            "models": {
              "assistant": {
                "model": "fake-assistant",
                "thinkingOffSupported": true,
                "params": {"chat_template_kwargs": {"enable_thinking": true, "custom": "keep"}}
              }
            }
          }
        }
      }
      """
    And the assistant writes "result.txt":
      """
      first edit
      """
    And the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    And the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    And the assistant writes "result.txt":
      """
      second edit
      """
    And the assistant replies "Both edits are complete"
    When I ask caretz "write the result" with --model local/assistant
    Then caretz finishes successfully
    And caretz contacted the assistant 5 times
    And caretz's error output contains "[loop-guard] repetition detected (reasoning), retrying with thinking off"
    And the file "result.txt" contains "second edit"
    And both retries reuse the earlier messages and append one note to the tool result
    And the thinking-off retry also carries the temporary note
    And only the second retry turns thinking off and preserves other template options
    And the next step carries neither the note nor the cut reply

  # Test: TestRepetitionEndsTurnAndKeepsCompletedWork (e2e/repetition_test.go)
  Scenario: a third loop ends the turn and keeps completed work
    Given the assistant writes "result.txt":
      """
      completed edit
      """
    And the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    And the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    And the assistant repeats "I should inspect the same configuration again. " 40 times in its reasoning
    When I ask caretz "write the result" with --model Qwen-test
    Then caretz exits with code 1
    And caretz contacted the assistant 4 times
    And the file "result.txt" contains "completed edit"
    And caretz's error output contains "[loop-guard] repetition detected (reasoning), ending the turn"
    And the session recorded a "LoopGuard.Repetition" event
    And the session history contains "repetition_loop"
    And the session history does not contain "[caretz] Your last reply was cut off because it kept repeating itself. Don't restart the analysis. Pick the next step and do it now."
    And the session history does not contain "I should inspect the same configuration again. "
