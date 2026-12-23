# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Teaching caretz my project
  As a developer
  I want to give caretz my project's rules, playbooks, and specialist agents
  So that it works the way my team does without me repeating myself

  # Test: TestCustomizationProjectRules (e2e/customization_test.go)
  Scenario: caretz follows the rules in my project's AGENTS.md
    Given I trust this project
    And a file "AGENTS.md" containing:
      """
      - Run `go test ./...` after Go changes.
      """
    And the assistant replies "Understood"
    When I ask caretz "fix the bug"
    Then caretz finishes successfully
    And the instructions the assistant received contains "Run `go test ./...` after Go changes."

  # Test: TestCustomizationOwnSystemPromptKeepsRules (e2e/customization_test.go)
  Scenario: my own system prompt still keeps the project's rules
    Given I trust this project
    And a file "AGENTS.md" containing:
      """
      - Ask before changing a public API.
      """
    And the assistant replies "Noted"
    When I ask caretz "fix the bug" with --system-prompt "You are a terse senior reviewer."
    Then caretz finishes successfully
    And the instructions the assistant received contains "You are a terse senior reviewer."
    And the instructions the assistant received contains "Ask before changing a public API."

  # Test: TestCustomizationSkillOffered (e2e/customization_test.go)
  Scenario: caretz knows about the skills in my project
    Given I trust this project
    And a file ".caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And the assistant replies "I can run a release check"
    When I ask caretz "what can you do?"
    Then caretz finishes successfully
    And the instructions the assistant received contains "release-check"
    And the instructions the assistant received contains "Verify a release candidate before tagging it."

  # Test: TestCustomizationInvalidSkillSkipped (e2e/customization_test.go)
  Scenario: a broken skill is left out without breaking the others
    A SKILL.md without a description isn't offered; the valid skill beside it still is.
    Given I trust this project
    And a file ".caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And a file ".caretz/skills/half-done/SKILL.md" containing:
      """
      ---
      name: half-done
      ---
      This skill has no description.
      """
    And the assistant replies "I can run a release check"
    When I ask caretz "what can you do?"
    Then caretz finishes successfully
    And the instructions the assistant received contains "release-check"
    And the instructions the assistant received does not contain "half-done"

  # Test: TestCustomizationSkillLoaded (e2e/customization_test.go)
  Scenario: caretz follows a skill when the task needs it
    Given I trust this project
    And a file ".caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And the assistant reads ".caretz/skills/release-check/SKILL.md"
    And the assistant replies "Running the release check"
    When I ask caretz "check the release candidate"
    Then caretz finishes successfully
    And what the assistant saw from reading ".caretz/skills/release-check/SKILL.md" contains "1. Run the tests."

  # Test: TestCustomizationPersonalSkill (e2e/customization_test.go)
  Scenario: my personal skills are available in every project
    Given I trust this project
    And a file "~/.config/caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: My personal release routine.
      ---
      Personal steps.
      """
    And the assistant replies "I can run your release routine"
    When I ask caretz "what can you do?"
    Then caretz finishes successfully
    And the instructions the assistant received contains "My personal release routine."

  # Test: TestCustomizationProjectSkillOverridesPersonal (e2e/customization_test.go)
  Scenario: a project skill replaces my personal skill with the same name
    Given I trust this project
    And a file "~/.config/caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: My personal release routine.
      ---
      Personal steps.
      """
    And a file ".caretz/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And the assistant replies "I will use the project's release check"
    When I ask caretz "what can you do?"
    Then caretz finishes successfully
    And the instructions the assistant received contains "Verify a release candidate before tagging it."
    And the instructions the assistant received does not contain "My personal release routine."

  # Test: TestCustomizationClaudeSkills (e2e/customization_test.go)
  Scenario: skills I already keep for Claude work without copying
    Given I trust this project
    And a file ".claude/skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And the assistant replies "I can run a release check"
    When I ask caretz "what can you do?"
    Then caretz finishes successfully
    And the instructions the assistant received contains "Verify a release candidate before tagging it."

  # Test: TestCustomizationSubagent (e2e/customization_test.go)
  Scenario: caretz hands a focused job to a specialist agent
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes for bugs.
      mode: subagent
      ---
      Review the change. Do not edit files.
      """
    And the assistant hands "review my latest change" to the "reviewer" agent
    And the "reviewer" agent replies "No bugs found"
    And the assistant replies "The reviewer found no bugs"
    When I ask caretz "get my change reviewed"
    Then caretz finishes successfully
    And caretz's answer contains "The reviewer found no bugs"
    And what the assistant saw from the "reviewer" agent contains "No bugs found"

  # Test: TestCustomizationBackgroundSubagentFinishesBeforeExit (e2e/customization_test.go)
  Scenario: a one-shot run waits for a specialist agent working in the background
    Given I trust this project
    And a file ".caretz/agents/searcher.md" containing:
      """
      ---
      description: Searches the code.
      mode: subagent
      permission:
        edit: deny
        bash: deny
      ---
      Search the code and report what you find.
      """
    And the assistant uses the "CallSubagent" tool with:
      """
      {"agent":"searcher","task":"find the callers","background":true}
      """
    And the assistant replies "Working on it"
    And the "searcher" agent replies "Working on it"
    And the assistant replies "The searcher found the callers"
    When I ask caretz "find the callers"
    Then caretz finishes successfully
    And caretz contacted the assistant 4 times
    And caretz's answer contains "The searcher found the callers"
    And caretz's error output contains "waiting for 1 background subagent(s) to finish"
    And the user message in the last request contains "Background subagent \"searcher\" completed."

  # Test: TestCustomizationSubagentResumesAfterCaretzIsKilled (e2e/customization_test.go)
  Scenario: a specialist agent cut short by a crash picks up where it stopped
    Given I trust this project
    And a file ".caretz/agents/searcher.md" containing:
      """
      ---
      description: Searches the code.
      mode: subagent
      permission:
        edit: deny
        bash: deny
      ---
      Search the code and report what you find.
      """
    And the assistant hands "find the callers" to the "searcher" agent
    And the "searcher" agent is still working when caretz is killed
    And the assistant uses the "ListSubagents" tool with:
      """
      {}
      """
    And the assistant resumes the "searcher" agent's interrupted run
    And the "searcher" agent replies "Found 3 callers"
    And the assistant replies "The searcher found 3 callers"
    When I ask caretz "find the callers" and caretz is killed mid-run
    And I repair that session
    And I continue that session with "finish finding the callers"
    Then caretz finishes successfully
    And caretz contacted the assistant 6 times
    And caretz's answer contains "The searcher found 3 callers"
    And what the assistant saw from resuming the "searcher" agent contains "Found 3 callers"
    And the tool result for "list" in the last request contains "searcher: interrupted (process_exit)"
    And the tool result for "list" in the last request contains "resumable: yes"
    And the user message in request 5 contains "Your earlier run ended as: interrupted"
    And the user message in request 5 contains "Original task:\nfind the callers"

  # Test: TestCustomizationBackgroundSubagentCanChangeFiles (e2e/customization_test.go)
  Scenario: a specialist agent that can change files does so in the background
    Given I trust this project
    And a file ".caretz/agents/fixer.md" containing:
      """
      ---
      description: Fixes bugs.
      mode: subagent
      ---
      Fix the bug.
      """
    And the assistant uses the "CallSubagent" tool with:
      """
      {"agent":"fixer","task":"fix it","background":true}
      """
    And the assistant replies "Working on it"
    And the "fixer" agent writes "fixed.txt":
      """
      fixed
      """
    And the "fixer" agent replies "Working on it"
    And the assistant replies "The fixer fixed it"
    When I ask caretz "fix it in the background"
    Then caretz finishes successfully
    And the file "fixed.txt" contains "fixed"
    And caretz's answer contains "The fixer fixed it"
    And the user message in the last request contains "Background subagent \"fixer\" completed."

  # Test: TestCustomizationCoordinatorDelegatesChanges (e2e/customization_test.go)
  Scenario: a coordinating session can't change files, so it delegates the change to an agent that can
    Given I trust this project
    And my caretz config is:
      """
      {
        "profile": "coordinator",
        "profiles": {
          "coordinator": {
            "main": {
              "plan": true,
              "disabledTools": ["Edit", "Write", "SendFile"],
              "systemPrompt": "You coordinate the team and delegate every change."
            }
          }
        }
      }
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And a file ".caretz/agents/fixer.md" containing:
      """
      ---
      description: Makes the requested change.
      mode: subagent
      ---
      Make the requested change.
      """
    And the assistant hands "rewrite notes.txt" to the "fixer" agent
    And the "fixer" agent runs:
      """
      echo rewritten > notes.txt
      """
    And the "fixer" agent replies "Rewrote notes.txt"
    And the assistant replies "The fixer rewrote your notes"
    When I ask caretz "rewrite my notes"
    Then caretz finishes successfully
    And the assistant cannot use the "Write" tool
    And the assistant cannot use the "Edit" tool
    And the instructions the assistant received contains "You coordinate the team"
    And the prompt the assistant received contains "You coordinate: this session can't change the workspace"
    And the file "notes.txt" contains "rewritten"
    And caretz's answer contains "The fixer rewrote your notes"
    And the fixer can use the Write tool and doesn't get the coordinator's prompt

  # Test: TestCustomizationCoordinatorDirectChangeFails (e2e/customization_test.go)
  Scenario: a coordinating session's own commands can't change files
    Given I trust this project
    And my caretz config is:
      """
      {
        "profile": "coordinator",
        "profiles": {
          "coordinator": {
            "main": {
              "plan": true,
              "disabledTools": ["Edit", "Write", "SendFile"],
              "systemPrompt": "You coordinate the team and delegate every change."
            }
          }
        }
      }
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And the assistant runs:
      """
      echo rewritten > notes.txt
      """
    And the assistant replies "I can't change files myself"
    When I ask caretz "rewrite my notes"
    Then caretz finishes successfully
    And the file "notes.txt" is "draft"

  # Test: TestCustomizationCoordinatorModeCannotBeSwitched (e2e/customization_test.go)
  Scenario: a coordinating session stays read-only when my editor asks for build mode
    The profile's main block fixes the session's mode, so only its subagents can change files.
    Given I trust this project
    And my caretz config is:
      """
      {
        "profile": "coordinator",
        "profiles": {
          "coordinator": {
            "main": {
              "plan": true,
              "disabledTools": ["Edit", "Write", "SendFile"],
              "systemPrompt": "You coordinate the team and delegate every change."
            }
          }
        }
      }
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And the assistant runs:
      """
      echo rewritten > notes.txt
      """
    And the assistant replies "I can't change files myself"
    When I switch my editor to build mode and ask caretz "rewrite my notes" from my editor
    Then the error my editor got contains "the profile's main block sets this session's mode"
    And the file "notes.txt" is "draft"

  # Test: TestCustomizationPlanFlagKeepsCoordinatorSubagentsReadOnly (e2e/customization_test.go)
  Scenario: with --plan, the subagents of a coordinating session can't change files either
    Given I trust this project
    And my caretz config is:
      """
      {
        "profile": "coordinator",
        "profiles": {
          "coordinator": {
            "main": {
              "plan": true,
              "disabledTools": ["Edit", "Write", "SendFile"],
              "systemPrompt": "You coordinate the team and delegate every change."
            }
          }
        }
      }
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And a file ".caretz/agents/fixer.md" containing:
      """
      ---
      description: Makes the requested change.
      mode: subagent
      ---
      Make the requested change.
      """
    And the assistant hands "rewrite notes.txt" to the "fixer" agent
    And the "fixer" agent runs:
      """
      echo rewritten > notes.txt
      """
    And the "fixer" agent replies "I could not write notes.txt"
    And the assistant replies "Nothing changed"
    When I ask caretz "rewrite my notes" with --plan
    Then caretz finishes successfully
    And the file "notes.txt" is "draft"
