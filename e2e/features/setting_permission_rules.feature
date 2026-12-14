# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Setting permission rules
  As a developer
  I want deny and ask rules, written the way Claude Code reads them
  So that the assistant never runs what I've ruled out

  # Test: TestPermissionsDenyRuleBlocksACommand (e2e/permissions_test.go)
  Scenario: a deny rule blocks a command, even inside a longer command line
    A project's deny rules apply right away: they can only narrow what runs.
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
      touch pushed.txt && git push origin main
      """
    And the assistant replies "Pushing is denied here."
    When I ask caretz "push my branch"
    Then caretz finishes successfully
    And the file "pushed.txt" does not exist
    And the tool result for "push" in the last request contains "Bash(git push *)"

  # Test: TestPermissionsDenyRuleProtectsAFile (e2e/permissions_test.go)
  Scenario: a Read deny rule keeps a file away from the assistant
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Read(./.env)"]}}}}
      """
    And a file ".env" containing:
      """
      API_TOKEN=very-secret
      """
    And the assistant reads ".env"
    And the assistant replies "That file is off limits."
    When I ask caretz "what's in .env?"
    Then caretz finishes successfully
    And what the assistant saw from reading ".env" does not contain "very-secret"
    And the tool result for "read" in the last request contains "Read(./.env)"

  # Test: TestPermissionsReadDenyHidesAFolderFromBash (e2e/permissions_test.go)
  Scenario: a Read deny rule hides a folder from Bash too
    The rule becomes a hidden path in the sandbox, so cat can't get around it.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)"]}}}}
      """
    And a file "secrets/api.key" containing:
      """
      STRIPE_KEY=very-secret
      """
    And the assistant runs:
      """
      cat secrets/api.key; cat SECRETS/api.key; ln -s secrets s && cat s/api.key
      """
    And the assistant replies "I can't read that file."
    When I ask caretz "what's the stripe key?"
    Then caretz finishes successfully
    And what the assistant saw from the command does not contain "very-secret"
    And the tool result for "cat" in the last request does not contain "very-secret"

  # Test: TestPermissionsReadDenyKeepsAFolderOutOfSearches (e2e/permissions_test.go)
  Scenario: a search from the project root skips a denied folder
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Read(./secrets/**)"]}}}}
      """
    And a file "secrets/api.key" containing:
      """
      STRIPE_KEY=very-secret
      """
    And a file "main.go" containing:
      """
      package main // STRIPE_KEY comes from the environment
      """
    And the assistant uses the "Grep" tool with:
      """
      {"pattern":"STRIPE_KEY"}
      """
    And the assistant uses the "Find" tool with:
      """
      {"pattern":"*"}
      """
    And the assistant replies "The key is read from the environment."
    When I ask caretz "where is STRIPE_KEY used?"
    Then caretz finishes successfully
    And the tool result for "grep" in the last request contains "main.go"
    And the tool result for "grep" in the last request does not contain "very-secret"
    And the tool result for "find" in the last request contains "main.go"
    And the tool result for "find" in the last request does not contain "api.key"

  # Test: TestPermissionsEditDenyMakesAFileReadOnlyToBash (e2e/permissions_test.go)
  Scenario: an Edit deny rule makes a file read-only to Bash too
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["Edit(./go.mod)"]}}}}
      """
    And a file "go.mod" containing:
      """
      module example
      """
    And the assistant runs:
      """
      echo 'module hacked' > go.mod
      """
    And the assistant replies "go.mod is protected."
    When I ask caretz "rename the module"
    Then caretz finishes successfully
    And the file "go.mod" is "module example\n"

  # Test: TestPermissionsAskRuleIsDeniedWithoutSomeoneToAsk (e2e/permissions_test.go)
  Scenario: an ask rule denies the call when no one can approve it
    With -p there is no one to ask, so the rule denies instead of waiting.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"ask": ["Bash(rm *)"]}}}}
      """
    And a file "build.log" containing:
      """
      old output
      """
    And the assistant runs:
      """
      rm build.log
      """
    And the assistant replies "I need your approval to delete it."
    When I ask caretz "clean up the log"
    Then caretz finishes successfully
    And the file "build.log" exists
    And the tool result for "rm" in the last request contains "no one can approve it"

  # Test: TestPermissionsDontAskDeniesWithoutAsking (e2e/permissions_test.go)
  Scenario: defaultMode dontAsk denies what an ask rule would ask about
    dontAsk only narrows: the call doesn't run, and the assistant is told why rather than that I refused.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"ask": ["Bash(rm *)"], "defaultMode": "dontAsk"}}}}
      """
    And a file "build.log" containing:
      """
      old output
      """
    And the assistant runs:
      """
      rm build.log
      """
    And the assistant replies "dontAsk is on, so I left the log."
    When I ask caretz "clean up the log"
    Then caretz finishes successfully
    And the file "build.log" exists
    And caretz's error output does not contain "dontAsk"
    And the tool result for "rm" in the last request contains "defaultMode dontAsk denies anything that needs approval"

  # Test: TestPermissionsBareDenyRemovesATool (e2e/permissions_test.go)
  Scenario: a bare deny rule takes a tool away
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"deny": ["WebFetch"]}}}}
      """
    And the assistant replies "OK."
    When I ask caretz "hello"
    Then caretz finishes successfully
    And the assistant cannot use the "WebFetch" tool
    And the assistant can use the "Read" tool

  # Test: TestPermissionsDefaultModePlanStartsInPlanMode (e2e/permissions_test.go)
  Scenario: defaultMode plan starts caretz in plan mode
    Plan mode only narrows what runs, so a settings file may turn it on.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"defaultMode": "plan"}}}}
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And the assistant runs:
      """
      cat notes.txt; echo rewritten > notes.txt
      """
    And the assistant replies "Here is my plan for your notes"
    When I ask caretz "tidy up my notes"
    Then caretz finishes successfully
    And what the assistant saw from the command contains "draft"
    And the file "notes.txt" is "draft"

  # Test: TestPermissionsProfilePlanSettingWinsOverDefaultMode (e2e/permissions_test.go)
  Scenario: a profile's own plan setting wins over defaultMode
    Given my caretz config is:
      """
      {"profiles": {"general": {"plan": false, "permissions": {"defaultMode": "plan"}}}}
      """
    And a file "notes.txt" containing:
      """
      draft
      """
    And the assistant runs:
      """
      echo rewritten > notes.txt
      """
    And the assistant replies "Rewrote your notes"
    When I ask caretz "tidy up my notes"
    Then caretz finishes successfully
    And the file "notes.txt" is "rewritten\n"

  # Test: TestPermissionsBypassModeIsIgnored (e2e/permissions_test.go)
  Scenario: settings can't switch the sandbox off
    defaultMode bypassPermissions is ignored with a warning; the sandbox stays on.
    Given my caretz config is:
      """
      {"profiles": {"general": {"permissions": {"defaultMode": "bypassPermissions"}}}}
      """
    And the assistant runs:
      """
      touch ../outside.txt
      """
    And the assistant replies "Done."
    When I ask caretz "write outside"
    Then caretz finishes successfully
    And caretz's error output contains "defaultMode \"bypassPermissions\" ignored"
    And the file "../outside.txt" does not exist
