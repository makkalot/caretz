# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Searching the web
  As a developer
  I want caretz's web search to keep working when one search service fails
  So that a used-up quota or an outage does not stop my task

  # Test: TestWebSearchPrefersBrave (e2e/websearch_test.go)
  Scenario: with both services set up, caretz searches with Brave
    Given the brave search service answers with status 200:
      """
      {"web":{"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","description":"What is new in Go 1.30"}]}}
      """
    And the tavily search service answers with status 200:
      """
      {"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","content":"What is new in Go 1.30"}]}
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 release notes"}
      """
    And the assistant replies "Go 1.30 is out"
    When I ask caretz "what is new in go 1.30?"
    Then caretz finishes successfully
    And what the assistant saw from the "WebSearch" tool contains "Go 1.30 Release Notes"
    And what the assistant saw from the "WebSearch" tool contains "source=brave"

  # Test: TestWebSearchFallsBackWhenBraveQuotaIsUsedUp (e2e/websearch_test.go)
  Scenario: when Brave's quota is used up, caretz searches with Tavily
    Given the brave search service answers with status 402:
      """
      {"error":{"code":"USAGE_LIMIT_EXCEEDED","detail":"monthly quota used up"}}
      """
    And the tavily search service answers with status 200:
      """
      {"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","content":"What is new in Go 1.30"}]}
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 release notes"}
      """
    And the assistant replies "Go 1.30 is out"
    When I ask caretz "what is new in go 1.30?"
    Then caretz finishes successfully
    And what the assistant saw from the "WebSearch" tool contains "Go 1.30 Release Notes"
    And what the assistant saw from the "WebSearch" tool contains "source=tavily"

  # Test: TestWebSearchReportsEveryFailedService (e2e/websearch_test.go)
  Scenario: when every service fails, the assistant is told why each one failed
    Given the brave search service answers with status 402:
      """
      {"error":{"code":"USAGE_LIMIT_EXCEEDED","detail":"monthly quota used up"}}
      """
    And the tavily search service answers with status 503:
      """
      {"error":"service unavailable"}
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 release notes"}
      """
    And the assistant replies "Web search is down right now"
    When I ask caretz "what is new in go 1.30?"
    Then caretz finishes successfully
    And what the assistant saw from the "WebSearch" tool contains "all web search providers failed"
    And what the assistant saw from the "WebSearch" tool contains "USAGE_LIMIT_EXCEEDED"
    And what the assistant saw from the "WebSearch" tool contains "status 503"
    And what the assistant saw from the "WebSearch" tool does not contain "Go 1.30 Release Notes"

  # Test: TestWebSearchStopsAtTheProfileLimit (e2e/websearch_test.go)
  Scenario: after using the turn's search budget, caretz can still read local files
    Given my caretz config is:
      """
      {"profiles":{"general":{"toolConfig":{"webSearch":{"maxPerTurn":2}}}}}
      """
    And the brave search service answers with status 200:
      """
      {"web":{"results":[{"title":"Go 1.30 Release Notes","url":"https://go.dev/doc/go1.30","description":"What is new in Go 1.30"}]}}
      """
    And a file "notes.txt" containing:
      """
      Local release notes
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 release notes"}
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 compatibility"}
      """
    And the assistant uses the "WebSearch" tool with:
      """
      {"query":"go 1.30 migration guide"}
      """
    And the assistant reads "notes.txt"
    And the assistant replies "I checked the release notes and could not verify the migration guide."
    When I ask caretz "check the Go release, migration guide, and my local notes"
    Then caretz finishes successfully
    And what the assistant saw from reading "notes.txt" contains "Local release notes"
    And the tool result for "first-search" in the last request contains "Go 1.30 Release Notes"
    And the tool result for "first-search" in the last request contains "[1 web search left this turn]"
    And the tool result for "second-search" in the last request contains "[0 web searches left this turn]"
    And the tool result for "over-budget" in the last request contains "web search limit reached (2 this turn)"

  # Test: TestWebSearchRejectsNegativeProfileLimit (e2e/websearch_test.go)
  Scenario: a negative search limit prevents caretz from starting
    Given my caretz config is:
      """
      {"profiles":{"general":{"toolConfig":{"webSearch":{"maxPerTurn":-1}}}}}
      """
    When I ask caretz "hello"
    Then caretz exits with code 2
    And caretz's error output contains "tools.webSearch.maxPerTurn must be non-negative"
