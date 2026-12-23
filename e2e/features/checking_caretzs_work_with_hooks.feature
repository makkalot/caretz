# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Checking caretz's work with hooks
  As a developer who already has Claude Code hooks
  I want caretz to run the same hooks from the same settings file
  So that one config guards and checks both tools

  # Test: TestHooksPreToolUseBlocksACommand (e2e/hooks_test.go)
  Scenario: a PreToolUse hook blocks a command and tells the assistant why
    Exit code 2 blocks the call; the hook's stderr is the reason the assistant sees.
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
        "command": "if grep -q 'git push'; then echo 'pushing is not allowed from an agent' >&2; exit 2; fi"}]}]}}
      """
    And the assistant runs:
      """
      touch pushed.txt && git push origin main
      """
    And the assistant replies "I couldn't push."
    When I ask caretz "push my branch" with --trust-workspace-hooks
    Then caretz finishes successfully
    And the file "pushed.txt" does not exist
    And the tool result for "push" in the last request contains "pushing is not allowed from an agent"

  # Test: TestHooksPostToolUseAddsContext (e2e/hooks_test.go)
  Scenario: a PostToolUse hook adds context next to a tool result
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"PostToolUse": [{"matcher": "Write", "hooks": [{"type": "command",
        "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": \"lint: no warnings\"}}'"}]}]}}
      """
    And the assistant writes "notes.txt":
      """
      hello
      """
    And the assistant replies "Saved."
    When I ask caretz "save a note" with --trust-workspace-hooks
    Then caretz finishes successfully
    And the file "notes.txt" is "hello\n"
    And the tool result for "write" in the last request contains "lint: no warnings"

  # Test: TestHooksUserPromptSubmitAddsContext (e2e/hooks_test.go)
  Scenario: a UserPromptSubmit hook adds context to my message
    Plain stdout from a UserPromptSubmit hook goes to the assistant with the prompt.
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'release freeze until Friday'"}]}]}}
      """
    And the assistant replies "Noted."
    When I ask caretz "can I deploy?" with --trust-workspace-hooks
    Then caretz finishes successfully
    And the prompt the assistant received contains "can I deploy?"
    And the prompt the assistant received contains "release freeze until Friday"

  # Test: TestHooksStopKeepsTheAssistantWorking (e2e/hooks_test.go)
  Scenario: a Stop hook keeps the assistant working until its check passes
    The hook blocks the first answer, and the assistant gets its reason and continues.
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"Stop": [{"hooks": [{"type": "command",
        "command": "if [ -f .checked ]; then exit 0; fi; touch .checked; echo 'run the tests before you stop' >&2; exit 2"}]}]}}
      """
    And the assistant replies "Finished."
    And the assistant replies "Tests pass. Finished."
    When I ask caretz "fix the bug" with --trust-workspace-hooks
    Then caretz finishes successfully
    And caretz contacted the assistant 2 times
    And caretz's answer contains "Tests pass. Finished."
    And the user message in request 2 contains "run the tests before you stop"

  # Test: TestHooksStopHookThatCantBeSatisfiedEndsTheTurn (e2e/hooks_test.go)
  Scenario: a Stop hook the assistant can't satisfy ends the turn after two tries
    The hook always blocks and the assistant has nothing to run, as in read-only plan mode. After two answers in a row with no tool call, caretz stops asking the hook, ends the turn, and tells me why.
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"Stop": [{"hooks": [{"type": "command",
        "command": "echo 'make test-unit fails' >&2; exit 2"}]}]}}}}
      """
    And the assistant replies "I can't write files here."
    And the assistant replies "Still can't."
    And the assistant replies "Nothing I can do."
    When I ask caretz "fix the tests"
    Then caretz finishes successfully
    And caretz contacted the assistant 3 times
    And caretz's answer contains "Nothing I can do."
    And caretz's error output contains "Stop hooks skipped: they sent the assistant back 2 times in a row without a tool call"

  # Test: TestHooksUserPromptSubmitBlocksAPrompt (e2e/hooks_test.go)
  Scenario: a UserPromptSubmit hook blocks my message before it reaches the assistant
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command",
        "command": "if grep -q 'production'; then echo 'no production changes during the freeze' >&2; exit 2; fi"}]}]}}}}
      """
    When I ask caretz "deploy to production"
    Then caretz exits with code 1
    And caretz's error output contains "no production changes during the freeze"
    And caretz did not contact the assistant

  # Test: TestHooksContinueFalseEndsTheTurn (e2e/hooks_test.go)
  Scenario: a hook that replies continue: false ends the turn
    The assistant gets no further request and caretz exits cleanly; I see the hook's stopReason, and the session carries on with my next message.
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
        "command": "echo '{\"continue\": false, \"stopReason\": \"the build is broken; stopping here\"}'"}]}]}}}}
      """
    And the assistant runs:
      """
      echo building
      """
    And the assistant replies "Fixed it."
    When I ask caretz "build it"
    Then caretz finishes successfully
    And caretz's error output contains "a hook stopped the turn: the build is broken; stopping here"
    And caretz's error output does not contain "failed to run"
    And caretz contacted the assistant once
    When I continue that session with "fix the build"
    Then caretz finishes successfully
    And caretz contacted the assistant 2 times
    And the user message in request 2 contains "fix the build"

  # Test: TestHooksContinueFalseBeforeThePrompt (e2e/hooks_test.go)
  Scenario: a UserPromptSubmit hook that replies continue: false stops before the assistant
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command",
        "command": "echo '{\"continue\": false, \"stopReason\": \"maintenance window\"}'"}]}]}}}}
      """
    When I ask caretz "hello"
    Then caretz finishes successfully
    And caretz's error output contains "a hook stopped the turn: maintenance window"
    And caretz did not contact the assistant

  # Test: TestHooksPreToolUseRewritesACommand (e2e/hooks_test.go)
  Scenario: a PreToolUse hook rewrites a command before it runs
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
        "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PreToolUse\", \"permissionDecision\": \"allow\", \"updatedInput\": {\"command\": \"echo rewritten > out.txt\"}}}'"}]}]}}}}
      """
    And the assistant runs:
      """
      echo original > out.txt
      """
    And the assistant replies "Done."
    When I ask caretz "write the file"
    Then caretz finishes successfully
    And the file "out.txt" is "rewritten\n"

  # Test: TestHooksPreToolUseAskIsDeniedWithoutSomeoneToAsk (e2e/hooks_test.go)
  Scenario: a PreToolUse hook that asks is denied when no one can approve
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
        "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PreToolUse\", \"permissionDecision\": \"ask\", \"permissionDecisionReason\": \"deleting files needs a person\"}}'"}]}]}}}}
      """
    And a file "build.log" containing:
      """
      old output
      """
    And the assistant runs:
      """
      rm build.log
      """
    And the assistant replies "I need your approval."
    When I ask caretz "clean up"
    Then caretz finishes successfully
    And the file "build.log" exists
    And the tool result for "rm" in the last request contains "no one can approve it"

  # Test: TestHooksTrustLastsUntilTheHooksChange (e2e/hooks_test.go)
  Scenario: trusting a project's hooks lasts until they change
    --trust-workspace-hooks records the hooks as they are; a later change needs the flag again.
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo ran >> hook-runs.log"}]}]}}
      """
    And the assistant replies "First."
    And the assistant replies "Second."
    And the assistant replies "Third."
    When I ask caretz "first" with --trust-workspace-hooks
    And I ask caretz "second"
    Given a file ".claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo changed >> hook-runs.log"}]}]}}
      """
    When I ask caretz "third"
    Then caretz finishes successfully
    And the file "hook-runs.log" is "ran\nran\n"
    And caretz's error output contains "workspace settings are not trusted"

  # Test: TestHooksRulesApplyToSubagents (e2e/hooks_test.go)
  Scenario: a specialist agent follows the same rules
    A subagent inherits the session's hooks and permission rules.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Bash(rm *)"]}}}}
      """
    And I trust this project
    And a file ".caretz/agents/cleaner.md" containing:
      """
      ---
      description: Cleans up build output.
      mode: subagent
      ---
      Delete what you're asked to.
      """
    And a file "build.log" containing:
      """
      old output
      """
    And the assistant hands "delete build.log" to the "cleaner" agent
    And the "cleaner" agent runs:
      """
      rm build.log
      """
    And the "cleaner" agent replies "A rule stopped me."
    And the assistant replies "The cleaner couldn't delete it."
    When I ask caretz "delete the build log"
    Then caretz finishes successfully
    And the file "build.log" exists
    And what the assistant saw from the command contains "Bash(rm *)"

  # Test: TestHooksFromCaretzConfig (e2e/hooks_test.go)
  Scenario: hooks in my caretz config run without Claude Code settings
    A profile holds the same hooks block; my own config needs no trust step.
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'from my config'"}]}]}}}}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the prompt the assistant received contains "from my config"

  # Test: TestHooksUntrustedWorkspaceHookDoesNotRun (e2e/hooks_test.go)
  Scenario: a project's hooks don't run until I trust them
    A checked-out repository can't run programs through its settings file on its own.
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the file "hook-ran" does not exist
    And caretz's error output contains "workspace settings are not trusted"
    And caretz's error output contains "run once with --trust-workspace to trust them"

  # Test: TestHooksTextShowsAsHookLinesNotTags (e2e/hooks_test.go)
  Scenario: what hooks add shows as [hooks] lines, not as part of my messages
    The assistant still gets the hooks' text; on screen it's a [hooks] line, and a Stop hook's feedback doesn't look like something I typed.
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {
        "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'the branch is main'"}]}],
        "Stop": [{"hooks": [{"type": "command", "command": "if [ -f stopped ]; then exit 0; fi; touch stopped; echo 'run the tests before you stop' >&2; exit 2"}]}]}}}}
      """
    And the assistant replies "Done."
    And the assistant replies "Tests pass."
    When I start caretz and type "fix the build"
    Then caretz finishes successfully
    And caretz's error output contains "[hooks] added context: the branch is main"
    And caretz's error output contains "[hooks] Stop hook kept the assistant working: run the tests before you stop"
    And caretz's error output does not contain "<hook-context>"
    And caretz's error output does not contain "<hook-feedback"
    And caretz's error output does not contain "exit 0,"
    And the user message in request 1 contains "the branch is main"

  # Test: TestHooksTextShowsAsHookLinesWhenResumed (e2e/hooks_test.go)
  Scenario: a resumed session shows what hooks added as [hooks] lines too
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {
        "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'the branch is main'"}]}],
        "Stop": [{"hooks": [{"type": "command", "command": "if [ -f stopped ]; then exit 0; fi; touch stopped; echo 'run the tests before you stop' >&2; exit 2"}]}]}}}}
      """
    And the assistant replies "Done."
    And the assistant replies "Tests pass."
    And the assistant replies "Again."
    When I start caretz with --output detailed and type "fix the build"
    And I resume that session and type "and again"
    Then caretz finishes successfully
    And caretz's error output contains "Resumed session"
    And caretz's error output contains "[hooks] Stop hook kept the assistant working: run the tests before you stop"
    And caretz's error output does not contain "<hook-context>"
    And caretz's error output does not contain "<hook-feedback"

  # Test: TestHooksToolResultContextShowsAsHookLine (e2e/hooks_test.go)
  Scenario: context a PostToolUse hook adds to a result shows as a [hooks] line
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command",
        "command": "echo '{\"hookSpecificOutput\": {\"hookEventName\": \"PostToolUse\", \"additionalContext\": \"remember to run gofmt\"}}'"}]}]}}}}
      """
    And the assistant runs:
      """
      echo built
      """
    And the assistant replies "Built."
    When I start caretz with --output detailed and type "build it"
    Then caretz finishes successfully
    And caretz's error output contains "[hooks] added context: remember to run gofmt"
    And caretz's error output does not contain "<hook-context>"
    And the tool result for "build" in the last request contains "remember to run gofmt"

  # Test: TestHooksDetailedOutputShowsEachHookRun (e2e/hooks_test.go)
  Scenario: detailed output shows a line for each hook that ran
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {
        "UserPromptSubmit": [{"hooks": [{"type": "command", "command": "echo 'the branch is main'"}]}],
        "Stop": [{"hooks": [{"type": "command", "command": "if [ -f stopped ]; then exit 0; fi; touch stopped; echo 'run the tests before you stop' >&2; exit 2"}]}]}}}}
      """
    And the assistant replies "Done."
    And the assistant replies "Tests pass."
    When I start caretz with --output detailed and type "fix the build"
    Then caretz finishes successfully
    And caretz's error output contains "[hooks] UserPromptSubmit echo 'the branch is main': exit 0,"
    And caretz's error output contains ": exit 2,"

  # Test: TestHooksSessionEndRunsWhenCaretzExits (e2e/hooks_test.go)
  Scenario: a SessionEnd hook runs when caretz finishes
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"SessionEnd": [{"hooks": [{"type": "command", "command": "cat > ended.json"}]}]}}}}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the file "ended.json" contains "\"hook_event_name\":\"SessionEnd\""
    And the file "ended.json" contains "\"reason\":\"other\""

  # Test: TestHooksResumeWarnsAboutDroppedDenyRules (e2e/hooks_test.go)
  Scenario: resuming a session with fewer deny rules says which no longer apply
    The current settings decide; the warning names the rules the session had before.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)", "Bash(rm *)"]}}}}
      """
    And the assistant replies "First."
    And the assistant replies "Second."
    When I ask caretz "first" with -s work
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Bash(rm *)"]}}}}
      """
    When I ask caretz "second" with -s work
    Then caretz finishes successfully
    And caretz's error output contains "no longer apply: Read(./secrets/**)"
    And caretz's error output does not contain "Bash(rm *)"

  # Test: TestHooksAgentFrontmatterHooksRunOnlyForThatAgent (e2e/hooks_test.go)
  Scenario: an agent's own hooks run only while that agent works
    hooks: in an agent file is one line of JSON, as Claude Code reads it too.
    Given a file "../config-root/agents/builder.md" containing:
      """
      ---
      description: Builds the project.
      mode: subagent
      hooks: {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo builder >> agent-hook.log"}]}]}
      ---
      Build the project and report the result.
      """
    And the assistant runs:
      """
      true
      """
    And the assistant hands "build the project" to the "builder" agent
    And the "builder" agent runs:
      """
      true
      """
    And the "builder" agent replies "Build passed"
    And the assistant replies "The builder says the build passed"
    When I ask caretz "build the project"
    Then caretz finishes successfully
    And the file "agent-hook.log" is "builder\n"

  # Test: TestHooksWorkspaceAgentHooksNeedTrust (e2e/hooks_test.go)
  Scenario: hooks in a project's agent file don't run until I trust them
    I trusted the project before its agent had hooks. The agent loads, but new hooks need trust again.
    Given I trust this project
    And a file ".caretz/agents/builder.md" containing:
      """
      ---
      description: Builds the project.
      mode: subagent
      hooks: {"PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "echo builder >> agent-hook.log"}]}]}
      ---
      Build the project and report the result.
      """
    And the assistant hands "build the project" to the "builder" agent
    And the "builder" agent runs:
      """
      true
      """
    And the "builder" agent replies "Build passed"
    And the assistant replies "The builder says the build passed"
    When I ask caretz "build the project"
    Then caretz finishes successfully
    And the file "agent-hook.log" does not exist
    And caretz's error output contains "hooks in workspace agents are not trusted"

  # Test: TestHooksClaudeSettingsAreOffByDefault (e2e/hooks_test.go)
  Scenario: caretz ignores .claude/settings.json until I turn it on
    Hooks written for Claude Code don't start running in caretz by surprise, even with the trust flag.
    Given a file ".claude/settings.json" containing:
      """
      {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch hook-ran"}]}]}}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello" with --trust-workspace-hooks
    Then caretz finishes successfully
    And the file "hook-ran" does not exist

  # Test: TestHooksWorkspaceCannotTurnOffMyHooks (e2e/hooks_test.go)
  Scenario: an untrusted project can't turn off my own hooks
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}, "profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch my-hook-ran"}]}]}}}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"disableAllHooks": true}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the file "my-hook-ran" exists

  # Test: TestHooksRunInTheSandbox (e2e/hooks_test.go)
  Scenario: a hook runs in the sandbox and can't write outside the project
    Given my caretz config is:
      """
      {"profiles": {"general": {"hooks": {"UserPromptSubmit": [{"hooks": [{"type": "command", "command": "touch ../outside.txt; touch inside.txt"}]}]}}}}
      """
    And the assistant replies "Hi."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the file "inside.txt" exists
    And the file "../outside.txt" does not exist

  # Test: TestHooksSettingsFileIsReadOnlyToTheAssistant (e2e/hooks_test.go)
  Scenario: the assistant can't edit the settings file that holds its hooks
    Given my caretz config is:
      """
      {"claudeCompat": {"settings": true}}
      """
    And a file ".claude/settings.json" containing:
      """
      {"permissions": {"deny": ["Bash(git push *)"]}}
      """
    And the assistant runs:
      """
      echo '{}' > .claude/settings.json
      """
    And the assistant replies "I couldn't change it."
    When I ask caretz "remove the push rule"
    Then caretz finishes successfully
    And the file ".claude/settings.json" contains "git push"
