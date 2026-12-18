# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Working in long conversations
  As a developer
  I want caretz to keep going when a conversation outgrows the model's context window
  So that long sessions don't stop or forget what we were doing

  # Test: TestCompactionKeepsWorking (e2e/compaction_test.go)
  Scenario: caretz summarizes the conversation and keeps working
    When the conversation no longer fits, caretz replaces older messages with a summary written by the assistant. The assistant can still use its tools afterwards.
    Given the assistant replies "The flow starts in auth.go"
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

  # Test: TestCompactionAtTheLocalServersContextWindow (e2e/compaction_test.go)
  Scenario: caretz compacts at the context window my local server reports
    My local llama.cpp server runs with a 2000-token context window and reports it as n_ctx at /props. I set no context window myself, so caretz asks the server and compacts once the conversation outgrows that window.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz asked my server for its context window
    And caretz's error output contains "ctx=2000 (server)"
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"

  # Test: TestConfiguredContextWindowBeatsTheLocalServer (e2e/compaction_test.go)
  Scenario: my configured context window wins over the one my local server reports
    My local server reports a 2000-token context window, but my config sets limit.context for the model. caretz uses my setting and never asks the server.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my caretz config is:
      """
      {
        "provider": {
          "local": {
            "options": {"baseURL": "http://127.0.0.1:1/v1"},
            "models": {"fake-model": {"limit": {"context": 1000000}}}
          }
        }
      }
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I ask caretz "map the authentication flow" with -model local/fake-model
    And I continue that session with "now fix the riskiest part" with -model local/fake-model
    Then caretz finishes successfully
    And caretz did not ask my server for its context window
    And caretz contacted the assistant 2 times
    And caretz's answer contains "I'll start with the token check"

  # Test: TestNoModelDiscoverySkipsTheContextWindowProbe (e2e/compaction_test.go)
  Scenario: --no-model-discovery keeps caretz from probing my local server
    My local server reports a 2000-token context window. With --no-model-discovery caretz sends it no metadata request and uses its 200k default instead, so the short conversation is never compacted.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I ask caretz "map the authentication flow" with --no-model-discovery
    And I continue that session with "now fix the riskiest part" with --no-model-discovery
    Then caretz finishes successfully
    And caretz did not ask my server for its context window
    And caretz contacted the assistant 2 times
    And caretz's answer contains "I'll start with the token check"

  # Test: TestContextSizeErrorTeachesCaretzTheWindow (e2e/compaction_test.go)
  Scenario: caretz remembers the context window from my local server's context-size error
    My local server does not report its context window, so caretz starts with its 200k default. When the server rejects a request for exceeding its 2000-token window, caretz remembers that limit, and my next sessions compact once the conversation outgrows it.
    Given my local model server does not report its context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my local model server rejects the next request for exceeding its 2000-token context window
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I ask caretz "summarize every file in the repository"
    And I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz's error output contains "ctx=2000 (server)"
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"

  # Test: TestModelsRefreshPicksUpANewContextWindow (e2e/compaction_test.go)
  Scenario: caretz models --refresh picks up my local server's new context window
    caretz remembers my local server's context window for a few minutes so it doesn't ask on every run. After I restart the server with a smaller window, caretz models --refresh asks again, so my next run uses the new window right away.
    Given my local model server reports a 4000-token context window
    And my caretz config is:
      """
      {
        "provider": {
          "local": {"options": {"baseURL": "$MODEL_SERVER"}}
        }
      }
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I ask caretz "map the authentication flow" with -v
    And my local model server restarts with a 2000-token context window
    And I run `caretz models --refresh`
    And I ask caretz "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz's error output contains "ctx=2000 (server)"
    And caretz's answer contains "I'll start with the token check"

  # Test: TestModelsSlashCommandShowsTheContextWindow (e2e/compaction_test.go)
  Scenario: /models shows the context window caretz uses and where it came from
    I want to know which context window caretz compacts at. /models prints it with its source: my config, my local server, or caretz's fallback.
    Given my local model server reports a 2000-token context window
    When I ask caretz "/models"
    Then caretz finishes successfully
    And caretz did not contact the assistant
    And caretz's answer contains "context window 2000 tokens (server)"
