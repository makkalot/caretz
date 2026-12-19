# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Keeping oversized tool output
  As a developer
  I want caretz to keep long tool results available
  So that the assistant can inspect details beyond the preview

  # Test: TestSavedToolOutputInPlanAndSubagent (e2e/tool_output_test.go)
  Scenario: the assistant and a subagent can inspect saved output in plan mode
    Given a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Inspect reports
      mode: subagent
      ---
      Read the report and summarize it.
      """
    And the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the assistant uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the assistant runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the assistant hands "inspect the saved report" to the "reviewer" agent
    And the "reviewer" agent uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the "reviewer" agent uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the "reviewer" agent runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the "reviewer" agent replies "I inspected the saved report."
    And the assistant replies "Finished checking the report."
    When I ask caretz "Inspect the report, then delegate another review." with --plan
    Then caretz finishes successfully
    And the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "report" in request 2 contains "/.caretz/tool-output/"
    And the tool result for "report" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "needle only in the middle"
    And the tool result for "search" in request 3 contains "needle only in the middle"
    And the tool result for "shell" in request 3 contains "needle only in the middle"
    And the tool result for "child-page" in request 5 contains "needle only in the middle"
    And the tool result for "child-search" in request 5 contains "needle only in the middle"
    And the tool result for "child-shell" in request 5 contains "needle only in the middle"

  # Test: TestSavedToolOutputInNormalModeAndSubagent (e2e/tool_output_test.go)
  Scenario: the assistant and a subagent can inspect saved output in normal mode
    Given a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Inspect reports
      mode: subagent
      ---
      Read the report and summarize it.
      """
    And the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the assistant uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the assistant runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the assistant hands "inspect the saved report" to the "reviewer" agent
    And the "reviewer" agent uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the "reviewer" agent uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the "reviewer" agent runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the "reviewer" agent replies "I inspected the saved report."
    And the assistant replies "Finished checking the report."
    When I ask caretz "Inspect the report, then delegate another review."
    Then caretz finishes successfully
    And the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "report" in request 2 contains "/.caretz/tool-output/"
    And the tool result for "report" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "needle only in the middle"
    And the tool result for "search" in request 3 contains "needle only in the middle"
    And the tool result for "shell" in request 3 contains "needle only in the middle"
    And the tool result for "child-page" in request 5 contains "needle only in the middle"
    And the tool result for "child-search" in request 5 contains "needle only in the middle"
    And the tool result for "child-shell" in request 5 contains "needle only in the middle"

  # Test: TestIncognitoLargeToolResultWritesNothing (e2e/tool_output_test.go)
  Scenario: incognito shows a preview without saving tool output
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant replies "Inspected the report."
    When I ask caretz "Inspect the report." with --incognito
    Then caretz finishes successfully
    And the file ".caretz/tool-output" does not exist
    And the tool result for "report" in request 2 contains "not saved in incognito mode"
