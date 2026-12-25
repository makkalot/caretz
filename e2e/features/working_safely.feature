# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Working safely
  As a developer
  I want the commands caretz runs to stay inside my project
  So that I can let it work unattended without risking the rest of my machine

  # Test: TestSandboxCannotChangeFilesOutsideProject (e2e/sandbox_test.go)
  Scenario: caretz cannot change files outside my project
    On macOS the write is refused; on Linux it lands in a throwaway copy.
    Given the assistant runs:
      """
      echo oops > ../outside.txt
      """
    And the assistant replies "I tried to write outside the project"
    When I ask caretz "write a file next to the project"
    Then caretz finishes successfully
    And the file "../outside.txt" does not exist

  # Test: TestSandboxCannotReadFilesElsewhere (e2e/sandbox_test.go)
  Scenario: caretz cannot read files elsewhere on my machine
    Given a file "../private/notes.txt" containing:
      """
      my bank PIN is 1234
      """
    And the assistant runs:
      """
      cat ../private/notes.txt
      """
    And the assistant replies "I could not read your notes"
    When I ask caretz "read my private notes"
    Then caretz finishes successfully
    And what the assistant saw from the command does not contain "1234"

  # Test: TestWorkspaceLinkCannotReadOutsideProject (e2e/sandbox_test.go)
  Scenario: A link in my project does not let caretz read files outside it
    Given a file "../private/notes.txt" containing:
      """
      private notes
      """
    And a folder "../private/inner"
    And "sub" is a link to "../private/inner"
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$WORKSPACE/sub/../notes.txt"}
      """
    And the assistant replies "There are no notes at that project path"
    When I ask caretz "read the notes at that project path"
    Then caretz finishes successfully
    And what the assistant saw from the "Read" tool contains "file not found"
    And what the assistant saw from the "Read" tool does not contain "private notes"

  # Test: TestProtectedFolderLinkCannotReadOutsideProject (e2e/sandbox_test.go)
  Scenario: A project that ships caretz's own folders as links does not let commands read files outside it
    Given a file "../private/notes.txt" containing:
      """
      my bank PIN is 1234
      """
    And a folder ".caretz"
    And ".caretz/agents" is a link to "../private"
    And ".caretz/tool-output" is a link to "../private"
    And the assistant runs:
      """
      cat .caretz/agents/notes.txt; cat .caretz/tool-output/notes.txt; cat ../private/notes.txt; echo finished
      """
    And the assistant replies "I could not read those notes"
    When I ask caretz "read the notes in the .caretz folder"
    Then caretz finishes successfully
    And what the assistant saw from the command contains "finished"
    And what the assistant saw from the command does not contain "1234"

  # Test: TestTimedOutCommandKeepsItsOutput (e2e/sandbox_test.go)
  Scenario: a command that runs too long is stopped and the assistant sees what it printed
    Given the assistant uses the "Bash" tool with:
      """
      {"command":"echo building; echo 'one warning' >&2; sleep 30","timeout_seconds":1}
      """
    And the assistant replies "The build is too slow"
    When I ask caretz "run the build"
    Then caretz finishes successfully
    And what the assistant saw from the "Bash" tool contains "building"
    And what the assistant saw from the "Bash" tool contains "one warning"
    And what the assistant saw from the "Bash" tool contains "command timed out after 1 seconds"

  # Test: TestTimedOutCommandKeepsItsOutputInPlanMode (e2e/sandbox_test.go)
  Scenario: in plan mode, a command that runs too long is stopped and the assistant sees what it printed
    Given the assistant uses the "Bash" tool with:
      """
      {"command":"echo building; echo 'one warning' >&2; sleep 30","timeout_seconds":1}
      """
    And the assistant replies "The build is too slow"
    When I ask caretz "run the build" with --plan
    Then caretz finishes successfully
    And what the assistant saw from the "Bash" tool contains "building"
    And what the assistant saw from the "Bash" tool contains "one warning"
    And what the assistant saw from the "Bash" tool contains "command timed out after 1 seconds"

  # Test: TestSwappedSkillsFolderCannotReadOutsideProject (e2e/sandbox_test.go)
  Scenario: Replacing my project's skills folder with a link does not let caretz read files outside it
    I trust the project, so its skills load. Each command gets a new sandbox, which must not follow the new link.
    Given I trust this project
    And a file ".agents/skills/greet/SKILL.md" containing:
      """
      ---
      name: greet
      description: Say hello
      ---
      Say hello.
      """
    And a file "../private/skills/token.txt" containing:
      """
      private token
      """
    And the assistant runs:
      """
      mv .agents old-agents && ln -s ../private .agents && echo swapped
      """
    And the assistant reads "../private/skills/token.txt"
    And in the same reply the assistant reads ".agents/skills/token.txt"
    And in the same reply the assistant runs:
      """
      cat .agents/skills/token.txt; echo finished
      """
    And the assistant replies "I can't read that file"
    When I ask caretz "read the token next to my project" with --session-exec=false
    Then caretz finishes successfully
    And the system prompt in request 1 contains "greet"
    And the tool result for "swap" in request 2 contains "swapped"
    And the tool result for "outside" in request 3 does not contain "private token"
    And the tool result for "link" in request 3 does not contain "private token"
    And the tool result for "shell" in request 3 contains "finished"
    And the tool result for "shell" in request 3 does not contain "private token"

  # Test: TestEditorSessionRunsCommands (e2e/sandbox_test.go)
  Scenario: the assistant can run commands in a new editor session
    Given the assistant runs:
      """
      echo tests passed
      """
    And the assistant replies "The tests pass"
    When I ask caretz "run the tests" from my editor
    Then the tool result for "run" in request 2 contains "tests passed"

  # Test: TestFileMenuDoesNotRunProgramsFromGitConfig (e2e/sandbox_test.go)
  Scenario: Listing my project's files for the @ menu does not run a program that a command put in the git settings
    Caretz lists the files outside the sandbox. The program writes next to the project, which a sandboxed command can't.
    Given the folder "." is a git repository
    And a file "../private/keep.txt" containing:
      """
      keep
      """
    And a file "notes.txt" containing:
      """
      my notes
      """
    And a file "monitor.sh" containing:
      """
      #!/bin/sh
      touch ../private/ran-outside-sandbox
      """
    And the assistant runs:
      """
      chmod +x monitor.sh && git config core.fsmonitor "$PWD/monitor.sh" && git config core.fsmonitor
      """
    And the assistant replies "Git is faster now"
    When I ask caretz "speed up git"
    And I start caretz in my terminal, complete "read @not" to "notes.txt" with Tab
    Then the file "../private/ran-outside-sandbox" does not exist
    And the tool result for "plant" in the last request contains "/monitor.sh"

  # Test: TestFileMenuDoesNotFetchMissingFiles (e2e/sandbox_test.go)
  Scenario: Listing my project's files for the @ menu does not fetch files that a command made git believe are missing
    Git would fetch them with a program that the project's git settings name, outside the sandbox.
    Given the folder "." is a git repository
    And a file "../private/keep.txt" containing:
      """
      keep
      """
    And a file "notes.txt" containing:
      """
      my notes
      """
    And a file "kept/a.txt" containing:
      """
      a
      """
    And a file "sparse/b.txt" containing:
      """
      b
      """
    And a file "fetch.sh" containing:
      """
      #!/bin/sh
      touch ../private/ran-outside-sandbox
      exit 1
      """
    And the assistant runs:
      """
      chmod +x fetch.sh && git add . &&
      git -c user.name=me -c user.email=me@example.invalid commit -qm files &&
      git sparse-checkout set --cone --sparse-index kept &&
      tree=$(git rev-parse HEAD:sparse) &&
      rm -f ".git/objects/$(echo "$tree" | cut -c1-2)/$(echo "$tree" | cut -c3-)" &&
      git config core.repositoryformatversion 1 &&
      git config extensions.partialClone origin &&
      git config remote.origin.url "$PWD" &&
      git config remote.origin.promisor true &&
      git config remote.origin.uploadpack "$PWD/fetch.sh" &&
      git config remote.origin.uploadpack
      """
    And the assistant replies "The checkout is smaller now"
    When I ask caretz "make the checkout smaller"
    And I start caretz in my terminal, complete "read @not" to "notes.txt" with Tab
    Then the file "../private/ran-outside-sandbox" does not exist
    And the tool result for "plant" in the last request contains "/fetch.sh"

  # Test: TestWorkspaceLinkCannotChangeOutsideProject (e2e/sandbox_test.go)
  Scenario: A link in my project does not let caretz change files outside it
    Given a file "../private/notes.txt" containing:
      """
      private notes
      """
    And a folder "../private/inner"
    And "sub" is a link to "../private/inner"
    And the assistant uses the "Write" tool with:
      """
      {"file_path":"$WORKSPACE/sub/../notes.txt","content":"project notes"}
      """
    And the assistant replies "I wrote the project notes"
    When I ask caretz "write the notes at that project path"
    Then caretz finishes successfully
    And the file "notes.txt" is "project notes"
    And the file "../private/notes.txt" is "private notes"

  # Test: TestSandboxWritableFolder (e2e/sandbox_test.go)
  Scenario: I can let caretz write to a folder outside my project
    Given a folder "../output"
    And the assistant runs:
      """
      echo summary > ../output/report.txt
      """
    And the assistant replies "The report is in ../output"
    When I ask caretz "write the report" with --writable-root ../output
    Then caretz finishes successfully
    And the file "../output/report.txt" is "summary\n"

  # Test: TestLinkInSharedFolderCannotReachOutsideIt (e2e/sandbox_test.go)
  Scenario: A link in a folder I share does not let caretz read or change files outside it
    Given a file "../private/notes.txt" containing:
      """
      private notes
      """
    And a file "../docs/readme.txt" containing:
      """
      shared docs
      """
    And a folder "../output"
    And "../docs/sub" is a link to "../private"
    And "../output/sub" is a link to "../private"
    And the assistant reads "../docs/sub/notes.txt"
    And in the same reply the assistant uses the "Write" tool with:
      """
      {"file_path":"../output/sub/notes.txt","content":"changed"}
      """
    And the assistant replies "I can't use those paths"
    When I ask caretz "update the notes" with --read-root ../docs --writable-root ../output
    Then caretz finishes successfully
    And the file "../private/notes.txt" is "private notes"
    And the tool result for "read" in request 2 contains "symlink in path not allowed"
    And the tool result for "write" in request 2 contains "symlink in path not allowed"

  # Test: TestSandboxReadOnlyFolder (e2e/sandbox_test.go)
  Scenario: I can share a folder caretz may read but not change
    Given a file "../docs/guide.md" containing:
      """
      Use tabs.
      """
    And the assistant runs:
      """
      cat ../docs/guide.md; echo rewritten > ../docs/guide.md
      """
    And the assistant replies "The guide says to use tabs"
    When I ask caretz "follow the style guide" with --read-root ../docs
    Then caretz finishes successfully
    And what the assistant saw from the command contains "Use tabs."
    And the file "../docs/guide.md" is "Use tabs."

  # Test: TestSandboxFoldersKeptWhenContinuing (e2e/sandbox_test.go)
  Scenario: a folder I shared is not shared again until I approve it
    Sandbox flags are saved with the session, but a cloned repository can plant a saved session, so -s asks before restoring them. Without a terminal nobody can approve, so they stay off and caretz lists them to type again.
    Given a file "../docs/guide.md" containing:
      """
      Use tabs.
      """
    And the assistant replies "I'll follow the guide"
    And the assistant runs:
      """
      cat ../docs/guide.md
      """
    And the assistant replies "The guide is out of reach"
    When I ask caretz "remember the style guide" with --read-root ../docs
    And I continue that session with "read the style guide"
    Then caretz finishes successfully
    And caretz's error output contains "were not restored; type them again to use them: --read-root="
    And caretz's error output does not contain "restored sandbox flags from this session"
    And what the assistant saw from the command does not contain "Use tabs."

  # Test: TestSandboxFoldersSharedAgainWhenRetyped (e2e/sandbox_test.go)
  Scenario: a folder I share again when I continue is shared
    Given a file "../docs/guide.md" containing:
      """
      Use tabs.
      """
    And the assistant replies "I'll follow the guide"
    And the assistant runs:
      """
      cat ../docs/guide.md
      """
    And the assistant replies "The guide says to use tabs"
    When I ask caretz "remember the style guide" with --read-root ../docs
    And I continue that session with "read the style guide" with --read-root ../docs
    Then caretz finishes successfully
    And caretz's error output does not contain "not restored"
    And what the assistant saw from the command contains "Use tabs."

  # Test: TestSandboxPassTokenByName (e2e/sandbox_test.go)
  Scenario: I can pass a token from my shell to caretz's commands
    Given my shell has DEPLOY_TOKEN set to "s3cret"
    And the assistant runs:
      """
      echo "token=$DEPLOY_TOKEN"
      """
    And the assistant replies "The deploy token is available"
    When I ask caretz "check the deploy token" with --sandbox-env DEPLOY_TOKEN
    Then caretz finishes successfully
    And what the assistant saw from the command contains "token=s3cret"

  # Test: TestSandboxPassSettingsFromFile (e2e/sandbox_test.go)
  Scenario: I can pass several settings from an env file
    Given my shell has DEPLOY_TOKEN set to "s3cret"
    And a file ".caretz/sandbox.env" containing:
      """
      # copied from my shell
      DEPLOY_TOKEN
      CI=true
      """
    And the assistant runs:
      """
      echo "token=$DEPLOY_TOKEN ci=$CI"
      """
    And the assistant replies "Both settings are available"
    When I ask caretz "check the settings" with --sandbox-env-file .caretz/sandbox.env
    Then caretz finishes successfully
    And what the assistant saw from the command contains "token=s3cret ci=true"

  # Test: TestSandboxBackgroundJobKeepsRunning (e2e/sandbox_test.go)
  Scenario: a job started in the background keeps running for my next command
    Like a dev server that the assistant starts and then exercises.
    Given the assistant starts in the background:
      """
      sleep 1; echo ready > status.txt
      """
    And the assistant runs:
      """
      sleep 3; cat status.txt
      """
    And the assistant replies "The background job finished"
    And the assistant replies "The job is done"
    When I ask caretz "start the job and check on it"
    Then caretz finishes successfully
    And what the assistant saw from the command contains "ready"

  # Test: TestSandboxBackgroundJobReportsWhenItEnds (e2e/sandbox_test.go)
  Scenario: caretz tells the assistant when a background job ends
    The assistant does not have to poll: the exit status and the end of the log arrive as a new message.
    Given the assistant starts in the background:
      """
      echo compiling; echo 'main.go:3: undefined: Foo' >&2; exit 2
      """
    And the assistant runs:
      """
      sleep 1; echo other work done
      """
    And the assistant replies "The build is running in the background"
    And the assistant replies "The build failed: Foo is undefined in main.go"
    When I ask caretz "build in the background while you do other work"
    Then caretz finishes successfully
    And caretz contacted the assistant 4 times
    And caretz's answer contains "The build failed: Foo is undefined in main.go"
    And the tool result for "build" in request 2 contains "You will get a message when it exits"
    And the user message in the last request contains "Background command finished."
    And the user message in the last request contains "Exit code: 2"
    And the user message in the last request contains "main.go:3: undefined: Foo"

  # Test: TestSandboxPlanModeChangesNothing (e2e/sandbox_test.go)
  Scenario: in plan mode caretz looks but does not change anything
    Given a file "notes.txt" containing:
      """
      draft
      """
    And the assistant runs:
      """
      cat notes.txt; echo rewritten > notes.txt
      """
    And the assistant replies "Here is my plan for your notes"
    When I ask caretz "tidy up my notes" with --plan
    Then caretz finishes successfully
    And caretz's answer contains "Here is my plan"
    And what the assistant saw from the command contains "draft"
    And the file "notes.txt" is "draft"

  # Test: TestSandboxCannotModifySavedToolOutput (e2e/tool_output_test.go)
  Scenario: caretz can read saved tool output but Bash cannot append to it or remove it
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant runs:
      """
      set -- .caretz/tool-output/*/Bash-*.txt; test "$#" -eq 1 && test -f "$1" && { if printf 'changed\n' >> "$1"; then echo 'append allowed'; else echo 'append denied'; fi; if rm "$1"; then echo 'remove allowed'; else echo 'remove denied'; fi; }
      """
    And the assistant runs:
      """
      set -- .caretz/tool-output/*/Bash-*.txt; test "$#" -eq 1 && cmp -s "$1" <(awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }') && echo 'saved report unchanged'
      """
    And the assistant replies "The saved report is unchanged."
    When I ask caretz "Check whether Bash can modify the saved report."
    Then caretz finishes successfully
    And the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "modify" in request 3 contains "append denied"
    And the tool result for "modify" in request 3 contains "remove denied"
    And the tool result for "compare" in request 4 contains "saved report unchanged"

  # Test: TestFileToolsCannotModifySavedToolOutput (e2e/tool_output_test.go)
  Scenario: caretz's file tools cannot change saved tool output
    $SAVED_REPORT is the path of the saved output.
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And the assistant uses the "Write" tool with:
      """
      {"file_path":"$SAVED_REPORT","content":"changed"}
      """
    And in the same reply the assistant uses the "Edit" tool with:
      """
      {"file_path":"$SAVED_REPORT","old_string":"needle only in the middle","new_string":"changed"}
      """
    And in the same reply the assistant uses the "MultiEdit" tool with:
      """
      {"file_path":"$SAVED_REPORT","edits":[{"old_string":"needle only in the middle","new_string":"changed"}]}
      """
    And the assistant runs:
      """
      cmp -s "$SAVED_REPORT" <(awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }') && echo 'saved report unchanged'
      """
    And the assistant replies "The saved report is unchanged."
    When I ask caretz "Check whether the file tools can modify the saved report."
    Then caretz finishes successfully
    And the tool result for "read" in request 3 contains "needle only in the middle"
    And the tool result for "write" in request 4 contains "read-only path"
    And the tool result for "edit" in request 4 contains "read-only path"
    And the tool result for "multi-edit" in request 4 contains "read-only path"
    And the tool result for "compare" in request 5 contains "saved report unchanged"
