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

  # Test: TestSessionsResumeCompactedLegacyHistory (e2e/sessions_test.go)
  Scenario: I can resume a compacted session saved by an older version
    The saved context has an unknown event before the earlier summary and an obsolete tool-batch prompt after the latest summary.
    Given the assistant replies "I'll run the integration tests"
    When I continue that session with "run the tests"
    Then caretz finishes successfully
    And caretz's answer contains "I'll run the integration tests"
    And the conversation the assistant received contains "<summary>\nThe token check is fixed\n</summary>"
    And the conversation the assistant received contains "Check the integration tag\nUse the integration tag"
    And the conversation the assistant received does not contain "Earlier summary"
    And caretz contacted the assistant once

  # Test: TestSessionsRepairInterruptedLegacyHistory (e2e/sessions_test.go)
  Scenario: I can repair and continue an interrupted session saved by an older version
    The saved context ends with an unfinished tool call and contains an obsolete tool-batch prompt.
    Given the assistant replies "I'll retry the lookup"
    When I continue that session with "continue"
    Then caretz exits with code 1
    And caretz's error output contains "caretz session repair legacy-interrupted"
    And caretz did not contact the assistant
    When I repair that session
    Then caretz's answer contains "Repaired session cli/legacy-interrupted"
    When I continue that session with "continue"
    Then caretz finishes successfully
    And caretz's answer contains "I'll retry the lookup"
    And the conversation the assistant received contains "Find the test tag"
    And the conversation the assistant received contains "[Tool execution was interrupted before a result was produced.]"
    And the conversation the assistant received contains "[The previous assistant turn was interrupted. No final response was produced.]"
    And caretz contacted the assistant once

  # Test: TestSessionsReplayReasoningForTheCurrentTurn (e2e/sessions_test.go)
  Scenario: the assistant keeps thinking across a tool call and starts fresh for my follow-up
    Given a file "notes.txt" containing:
      """
      Use the integration tag
      """
    And the assistant thinks "  Check the project notes.\n"
    And in the same reply the assistant reads "notes.txt"
    And the assistant replies "Use the integration tag"
    And in the same reply the assistant thinks "I found the tag."
    And the assistant replies "I'll check the integration tests"
    When I ask caretz "find the test tag"
    And I continue that session with "check the tests"
    Then caretz finishes successfully
    And what the assistant saw from reading "notes.txt" contains "Use the integration tag"
    And the assistant's prior thinking in request 2 is "  Check the project notes.\n"
    And the assistant's prior thinking in the last request is ""

  # Test: TestSessionsReplayReasoningAfterIStopAndContinue (e2e/sessions_test.go)
  Scenario: the assistant keeps its thinking when I stop it and type continue
    Typing a message after stopping a turn carries on that turn, so the assistant's thinking from before the stop is sent back with it.
    Given a file "notes.txt" containing:
      """
      Use the integration tag
      """
    And the assistant thinks "Check the project notes."
    And in the same reply the assistant reads "notes.txt"
    And the assistant is still working when caretz is killed
    And the assistant replies "The tag is integration"
    When I ask caretz "find the test tag" and caretz is killed mid-run
    And I repair that session
    And I continue that session with "continue"
    Then caretz finishes successfully
    And caretz's answer contains "The tag is integration"
    And the assistant's prior thinking in the last request is "Check the project notes."

  # Test: TestSessionsReplayReasoningAcrossResume (e2e/sessions_test.go)
  Scenario: the assistant can keep thinking across a resume on the same model
    Given my caretz config is:
      """
      {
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
      }
      """
    And the assistant thinks "Keep the API compatible."
    And in the same reply the assistant replies "I checked the API"
    And the assistant replies "I kept the same API"
    And the assistant replies "I'll confirm the change"
    When I ask caretz "check the API" with --model gpu/qwen
    And I continue that session with "implement the change" with --model gpu/qwen
    And I continue that session with "check the change" with --model gpu/other
    Then caretz finishes successfully
    And the assistant's prior thinking in request 2 is "Keep the API compatible."
    And the assistant's prior thinking in the last request is ""
    And the local Qwen model receives preserve_thinking

  # Test: TestSessionsReplayResponsesReasoningForTheCurrentTurn (e2e/sessions_test.go)
  Scenario: the assistant uses encrypted thinking during a tool loop and starts fresh on resume
    Given a file "notes.txt" containing:
      """
      Use the integration tag.
      """
    And my caretz config is:
      """
      {
        "provider": {
          "mock": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"test": {"protocol": "responses", "reasoningReplay": "current-turn"}}
          }
        }
      }
      """
    And the assistant thinks "encrypted-notes"
    And in the same reply the assistant reads "notes.txt"
    And the assistant replies "Use the integration tag"
    And the assistant replies "I'll check the integration tests"
    When I ask caretz "find the test tag" with --model mock/test
    And I continue that session with "check the tests" with --model mock/test
    Then caretz finishes successfully
    And what the assistant saw from reading "notes.txt" contains "Use the integration tag."
    And the assistant's encrypted thinking in request 2 is "encrypted-notes"
    And the assistant's encrypted thinking in the last request is ""

  # Test: TestSessionsReplayResponsesReasoningAcrossResume (e2e/sessions_test.go)
  Scenario: the assistant can keep encrypted thinking across tool use and session resume
    Given a file "notes.txt" containing:
      """
      Use the integration tag.
      """
    And my caretz config is:
      """
      {
        "provider": {
          "mock": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"test": {"protocol": "responses", "reasoningReplay": "all"}}
          }
        }
      }
      """
    And the assistant thinks "encrypted-notes"
    And in the same reply the assistant reads "notes.txt"
    And the assistant replies "Use the integration tag"
    And the assistant replies "I'll check the integration tests"
    When I ask caretz "find the test tag" with --model mock/test
    And I continue that session with "check the tests" with --model mock/test
    Then caretz finishes successfully
    And what the assistant saw from reading "notes.txt" contains "Use the integration tag."
    And the assistant's encrypted thinking in request 2 is "encrypted-notes"
    And the assistant's encrypted thinking in the last request is "encrypted-notes"

  # Test: TestSessionsRejectInvalidReasoningReplay (e2e/sessions_test.go)
  Scenario: caretz reports an invalid reasoning replay setting before asking the assistant
    Given my caretz config is:
      """
      {
        "provider": {
          "gpu": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"model": {"reasoningReplay": "always"}}
          }
        }
      }
      """
    When I ask caretz "check the API" with --model gpu/model
    Then caretz exits with code 1
    And caretz's error output contains "reasoningReplay must be one of off, current-turn or all"
    And caretz did not contact the assistant

  # Test: TestSessionsDisableReasoningReplay (e2e/sessions_test.go)
  Scenario: the assistant receives the tool result with reasoning replay off
    Given my caretz config is:
      """
      {
        "provider": {
          "gpu": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"model": {"reasoningReplay": "off"}}
          }
        }
      }
      """
    And a file "notes.txt" containing:
      """
      Use the integration tag
      """
    And the assistant thinks "Check the project notes."
    And in the same reply the assistant reads "notes.txt"
    And the assistant replies "Use the integration tag"
    When I ask caretz "find the test tag" with --model gpu/model
    Then caretz finishes successfully
    And caretz contacted the assistant 2 times
    And what the assistant saw from reading "notes.txt" contains "Use the integration tag"
    And the assistant's prior thinking in request 2 is ""

  # Test: TestSessionsRejectNonPositiveReasoningReplayBudget (e2e/sessions_test.go)
  Scenario: caretz reports a zero reasoning replay budget before asking the assistant
    Given my caretz config is:
      """
      {
        "provider": {
          "gpu": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"model": {"reasoningReplayBudget": 0}}
          }
        }
      }
      """
    When I ask caretz "check the API" with --model gpu/model
    Then caretz exits with code 1
    And caretz's error output contains "reasoningReplayBudget must be positive"
    And caretz did not contact the assistant

  # Test: TestSessionsRejectDeepSeekReasoningReplayBudgetWithAll (e2e/sessions_test.go)
  Scenario: caretz reports that DeepSeek with all replay cannot use a reasoning replay budget
    Given my caretz config is:
      """
      {
        "provider": {
          "gpu": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"deepseek": {"reasoningReplay": "all", "reasoningReplayBudget": 12}}
          }
        }
      }
      """
    When I ask caretz "check the API" with --model gpu/deepseek
    Then caretz exits with code 1
    And caretz's error output contains "reasoningReplayBudget cannot be used with DeepSeek reasoningReplay all"
    And caretz did not contact the assistant

  # Test: TestSessionsTrimReasoningOverBudget (e2e/sessions_test.go)
  Scenario: caretz drops older thinking when tool steps exceed the reasoning replay budget
    Given my caretz config is:
      """
      {
        "provider": {
          "gpu": {
            "options": {"baseURL": "$MODEL_ENDPOINT"},
            "models": {"model": {"reasoningReplay": "current-turn", "reasoningReplayBudget": 12}}
          }
        }
      }
      """
    And a file "api.txt" containing:
      """
      Use the integration tag
      """
    And a file "tests.txt" containing:
      """
      The integration tests use the same tag
      """
    And the assistant thinks "Read API."
    And in the same reply the assistant reads "api.txt"
    And the assistant thinks "Read the tests."
    And in the same reply the assistant reads "tests.txt"
    And the assistant thinks "Compare the files."
    And in the same reply the assistant reads "api.txt"
    And the assistant replies "The files agree on the integration tag"
    When I ask caretz "compare the API and test notes" with --model gpu/model
    Then caretz finishes successfully
    And caretz contacted the assistant 4 times
    And the assistant's prior thinking in request 2 is "Read API."
    And the assistant's prior thinking in request 3 is "Read API.Read the tests."
    And the assistant's prior thinking in request 4 is "Compare the files."
