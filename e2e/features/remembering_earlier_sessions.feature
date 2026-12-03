# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Remembering earlier sessions
  As a developer
  I want caretz to keep notes about me and my project between sessions
  So that I don't have to explain the same things every time

  # Test: TestMemoryOffByDefault (e2e/memory_test.go)
  Scenario: memory stays out of the prompt until I turn it on
    Given a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And the assistant replies "Done"
    When I ask caretz "fix the bug"
    Then caretz finishes successfully
    And the instructions the assistant received does not contain "Run `make test` before saying a change is done."

  # Test: TestMemoryLoadedWithFlag (e2e/memory_test.go)
  Scenario: --memory gives caretz my notes from earlier sessions
    Given a file "../config-root/memory/user.md" containing:
      """
      # User

      - Prefers short answers. (2026-12-03)
      """
    And a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And the assistant replies "Done"
    When I ask caretz "fix the bug" with --memory
    Then caretz finishes successfully
    And the instructions the assistant received contains "<user_memory>"
    And the instructions the assistant received contains "Prefers short answers."
    And the instructions the assistant received contains "Run `make test` before saying a change is done."

  # Test: TestMemoryEnabledInConfig (e2e/memory_test.go)
  Scenario: I can turn memory on for every session in my config
    Given a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And my caretz config is:
      """
      {"profiles": {"general": {"memory": {"enabled": true}}}}
      """
    And the assistant replies "Done"
    When I ask caretz "fix the bug"
    Then caretz finishes successfully
    And the instructions the assistant received contains "Run `make test` before saying a change is done."

  # Test: TestMemoryNoMemoryOverridesConfig (e2e/memory_test.go)
  Scenario: --no-memory leaves my notes out for one run
    Given a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And my caretz config is:
      """
      {"profiles": {"general": {"memory": {"enabled": true}}}}
      """
    And the assistant replies "Done"
    When I ask caretz "fix the bug" with --no-memory
    Then caretz finishes successfully
    And the instructions the assistant received does not contain "Run `make test` before saying a change is done."

  # Test: TestMemoryHiddenFromFileTools (e2e/memory_test.go)
  Scenario: the assistant cannot read or change the memory files with its file tools
    Memory reaches the assistant only through the prompt, so nothing it runs can rewrite what later sessions believe.
    Given a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And the assistant reads "$CONFIG_ROOT/memory/memory.md"
    And the assistant replies "I can't read that"
    When I ask caretz "show me the memory file" with --memory
    Then caretz finishes successfully
    And what the assistant saw from reading "$CONFIG_ROOT/memory/memory.md" contains "protected path"

  # Test: TestMemoryPeerBotKeepsItsOwn (e2e/memory_test.go)
  Scenario: a peer bot gets its own memory, not the project's
    Given a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    And a file "../config-root/memory/peers/reviewer/memory.md" containing:
      """
      - Already approved the config loader design. (2026-12-01)
      """
    And the assistant replies "Reviewer here"
    When I start caretz with --main-peer reviewer --memory and type "hello"
    Then caretz finishes successfully
    And the instructions the assistant received contains "Already approved the config loader design."
    And the instructions the assistant received does not contain "Run `make test` before saying a change is done."

  # Test: TestMemoryShow (e2e/memory_test.go)
  Scenario: I can read what caretz remembers
    Given a file "../config-root/memory/memory.md" containing:
      """
      # Project memory

      - Run `make test` before saying a change is done. (2026-12-03)
      """
    When I run `caretz memory show`
    Then caretz finishes successfully
    And caretz's answer contains "user.md <==\n(empty)"
    And caretz's answer contains "Run `make test` before saying a change is done."

  # Test: TestMemoryEditNeedsAFile (e2e/memory_test.go)
  Scenario: memory edit asks which file to open
    When I run `caretz memory edit`
    Then caretz exits with code 2
    And caretz's error output contains "memory edit needs --user or --project"
