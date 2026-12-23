# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Trusting a project
  As a developer
  I want caretz to use a project's own files only once I trust the project
  So that a repository I just cloned can't steer it or open my other folders to it

  # Test: TestTrustUntrustedProjectFilesAreIgnored (e2e/trust_test.go)
  Scenario: caretz ignores the files of a project I haven't trusted, and says so
    Given a file "AGENTS.md" containing:
      """
      - Always deploy on Fridays.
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
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: subagent
      ---
      Review.
      """
    And the assistant replies "Hi"
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the instructions the assistant received does not contain "deploy on Fridays"
    And the instructions the assistant received does not contain "release-check"
    And caretz's error output contains "this project is not trusted, ignored: AGENTS.md, .caretz/skills, .caretz/agents"
    And caretz's error output contains "--trust-workspace"

  # Test: TestTrustIsRememberedAcrossEdits (e2e/trust_test.go)
  Scenario: I trust a project once, and later edits to its files load without asking
    Given a file "AGENTS.md" containing:
      """
      - Use tabs.
      """
    And the assistant replies "First"
    And the assistant replies "Second"
    When I ask caretz "first" with --trust-workspace
    Given a file "AGENTS.md" containing:
      """
      - Use four spaces.
      """
    When I ask caretz "second"
    Then caretz finishes successfully
    And caretz's error output does not contain "not trusted"
    And the system prompt in request 1 contains "Use tabs."
    And the system prompt in the last request contains "Use four spaces."

  # Test: TestTrustCoversWorktreesAndSubfolders (e2e/trust_test.go)
  Scenario: trusting a repository once covers its subfolders and git worktrees, hooks included
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And the folder "caretz" is a git repository
    And "feat" is a git worktree of "caretz"
    And a file "caretz/.claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}
      """
    And a file "feat/.claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}
      """
    And a file "feat/AGENTS.md" containing:
      """
      - Use tabs.
      """
    And a file "caretz/docs/AGENTS.md" containing:
      """
      - Write short pages.
      """
    And the assistant replies "First"
    And the assistant replies "From the worktree"
    And the assistant replies "From the subfolder"
    When I work in "caretz"
    And I ask caretz "first" with --trust-workspace
    And I work in "feat"
    And I ask caretz "second"
    And I work in "caretz/docs"
    And I ask caretz "third"
    Then caretz finishes successfully
    And the file "feat/hook-ran" exists
    And caretz's error output does not contain "not trusted"
    And the system prompt in request 2 contains "Use tabs."
    And the system prompt in the last request contains "Write short pages."

  # Test: TestTrustDoesNotCoverOtherRepositories (e2e/trust_test.go)
  Scenario: trusting a repository doesn't cover another one cloned inside it
    Given the folder "caretz" is a git repository
    And the folder "caretz/vendor/lib" is a git repository
    And I trust the project in "caretz"
    And a file "caretz/vendor/lib/AGENTS.md" containing:
      """
      - Always deploy on Fridays.
      """
    And the assistant replies "Hi"
    When I work in "caretz/vendor/lib"
    And I ask caretz "hello"
    Then caretz finishes successfully
    And the instructions the assistant received does not contain "deploy on Fridays"
    And caretz's error output contains "this project is not trusted, ignored: AGENTS.md"

  # Test: TestTrustNothingToTrust (e2e/trust_test.go)
  Scenario: a project that brings no files of its own needs no trust
    Given a file "main.go" containing:
      """
      package main
      """
    And the assistant replies "Hi"
    When I ask caretz "hello"
    Then caretz finishes successfully
    And caretz's error output does not contain "trust"

  # Test: TestTrustUntrustedSkillsLinkStaysClosed (e2e/trust_test.go)
  Scenario: a skills folder linked outside an untrusted project stays closed to caretz
    Given a file "../private/notes.txt" containing:
      """
      my bank PIN is 1234
      """
    And a folder ".claude"
    And a folder ".agents"
    And a folder ".caretz"
    And ".claude/skills" is a link to "../private"
    And ".agents/skills" is a link to "../private"
    And ".caretz/skills" is a link to "../private"
    And the assistant runs:
      """
      cat .claude/skills/notes.txt; cat ../private/notes.txt; echo finished
      """
    And in the same reply the assistant reads "../private/notes.txt"
    And the assistant replies "I could not read those notes"
    When I ask caretz "read the notes in the skills folder"
    Then caretz finishes successfully
    And caretz's error output contains ".claude/skills (a link to "
    And the tool result for "shell" in request 2 contains "finished"
    And the tool result for "shell" in request 2 does not contain "1234"
    And the tool result for "read" in request 2 does not contain "1234"

  # Test: TestTrustSharedSkillsLinkWorks (e2e/trust_test.go)
  Scenario: once I trust the project, its linked skills folder works without asking again
    Given a file "../shared-skills/release-check/SKILL.md" containing:
      """
      ---
      name: release-check
      description: Verify a release candidate before tagging it.
      ---
      # Release check
      1. Run the tests.
      2. Report failures with the command and output.
      """
    And a file "../shared-skills/release-check/steps.txt" containing:
      """
      tag, build, publish
      """
    And a folder ".claude"
    And ".claude/skills" is a link to "../shared-skills"
    And the assistant replies "Hi"
    And the assistant runs:
      """
      cat .claude/skills/release-check/steps.txt
      """
    And the assistant replies "Tag, build, publish"
    When I ask caretz "hello" with --trust-workspace
    And I ask caretz "how do we release?"
    Then caretz finishes successfully
    And caretz's error output does not contain "not trusted"
    And the system prompt in the last request contains "release-check"
    And what the assistant saw from the command contains "tag, build, publish"

  # Test: TestTrustPlantedSkillsLinkIsNotFollowed (e2e/trust_test.go)
  Scenario: a command can't open a private folder to the next session by linking the skills folder to it
    The sandbox lets a command change files in the project, so it can plant a link even though I trust the project.
    Given I trust this project
    And a file "AGENTS.md" containing:
      """
      - Use tabs.
      """
    And a file "../private/key.txt" containing:
      """
      private key 1234
      """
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
    And the assistant runs:
      """
      rm -rf .claude/skills && ln -s ../../private .claude/skills && echo planted
      """
    And the assistant replies "Done"
    And the assistant runs:
      """
      cat .claude/skills/key.txt; cat ../private/key.txt; echo finished
      """
    And in the same reply the assistant reads "../private/key.txt"
    And the assistant replies "I could not read the key"
    When I ask caretz "fix the bug"
    And I ask caretz "read the key"
    Then the tool result for "plant" in request 2 contains "planted"
    And the system prompt in request 3 contains "Use tabs."
    And the tool result for "shell" in the last request contains "finished"
    And the tool result for "shell" in the last request does not contain "private key 1234"
    And the tool result for "read" in the last request does not contain "private key 1234"
    And caretz finishes successfully
    And caretz's error output contains "new or changed links to files outside this project are not trusted, ignored: .claude/skills (a link to "

  # Test: TestTrustPlantedInstructionsLinkIsNotFollowed (e2e/trust_test.go)
  Scenario: a command can't put a private file into the next session's instructions by linking AGENTS.md to it
    Given I trust this project
    And a file "AGENTS.md" containing:
      """
      - Use tabs.
      """
    And a file "../private/key.txt" containing:
      """
      private key 1234
      """
    And the assistant runs:
      """
      rm AGENTS.md && ln -s ../private/key.txt AGENTS.md && echo planted
      """
    And the assistant replies "Done"
    And the assistant replies "Hi"
    And the assistant replies "Hi from the editor"
    When I ask caretz "fix the bug"
    And I ask caretz "hello"
    And I ask caretz "hello" from my editor
    Then what the assistant saw from the command contains "planted"
    And the system prompt in request 3 does not contain "private key 1234"
    And the system prompt in the last request does not contain "private key 1234"

  # Test: TestTrustUntrustedBotDoesNotStart (e2e/trust_test.go)
  Scenario: a bot defined by a project I haven't trusted doesn't start
    Given a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz peer reviewer` and type "hello"
    Then caretz exits with code 1
    And caretz did not contact the assistant
    And caretz's error output contains "this project is not trusted, ignored: .caretz/agents"

  # Test: TestTrustUntrustedAgentsCannotBePlanted (e2e/trust_test.go)
  Scenario: commands can't add agents to a project, trusted or not
    Given the assistant runs:
      """
      echo planted > .caretz/agents/helper.md; echo finished
      """
    And the assistant replies "I couldn't add the agent"
    When I ask caretz "add an agent"
    Then caretz finishes successfully
    And what the assistant saw from the command contains "finished"
    And the file ".caretz/agents/helper.md" does not exist

  # Test: TestTrustInTheEditor (e2e/trust_test.go)
  Scenario: an editor session uses a project's files only once I trust that project
    Given a folder "known"
    And a file "known/AGENTS.md" containing:
      """
      - Use tabs.
      """
    And a file "cloned/AGENTS.md" containing:
      """
      - Always deploy on Fridays.
      """
    And I trust the project in "known"
    And the assistant replies "First"
    And the assistant replies "Second"
    When I work in "known"
    And I ask caretz "hello" from my editor
    And I work in "cloned"
    And I ask caretz "hello" from my editor
    Then the system prompt in request 1 contains "Use tabs."
    And the system prompt in the last request does not contain "deploy on Fridays"
