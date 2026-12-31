# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Working with files
  As a developer
  I want caretz to read and change the files in my project
  So that it can make the changes I ask for

  # Test: TestFilesReads (e2e/files_test.go)
  Scenario: caretz reads a file to answer my question
    Given a file "main.go" containing:
      """
      package main

      func main() {}
      """
    And the assistant reads "main.go"
    And the assistant replies "main.go has an empty main function"
    When I ask caretz "what does main.go do?"
    Then caretz finishes successfully
    And caretz's answer contains "empty main function"
    And what the assistant saw from reading "main.go" contains "func main() {}"

  # Test: TestFilesReadsNonEnglishText (e2e/files_test.go)
  Scenario: caretz reads a long file of non-English text
    Caretz checks the first 4096 bytes to tell text from binary. Here that cut falls inside a character.
    Given a large file "notes.txt" repeating "日本\n" 800 times
    And the assistant reads "notes.txt"
    And the assistant replies "The notes repeat the word for Japan"
    When I ask caretz "what do my notes say?"
    Then caretz finishes successfully
    And what the assistant saw from reading "notes.txt" contains "1: 日本"
    And what the assistant saw from reading "notes.txt" does not contain "Binary file contents are not shown"

  # Test: TestFilesSearchCutsLongLinesBetweenCharacters (e2e/files_test.go)
  Scenario: searching a very long line of non-English text shows whole characters
    Grep shows 500 characters of a line. Cutting this one after 500 bytes would split a character.
    Given a large file "notes.txt" repeating "日本 " 800 times
    And the assistant uses the "Grep" tool with:
      """
      {"pattern":"日本","path":"notes.txt"}
      """
    And the assistant replies "The notes repeat the word for Japan"
    When I ask caretz "where do my notes mention Japan?"
    Then caretz finishes successfully
    And the tool result for "search" in request 2 contains "日本 ... [truncated]"
    And the tool result for "search" in request 2 does not contain "�"

  # Test: TestFilesWrites (e2e/files_test.go)
  Scenario: caretz creates a new file
    Given the assistant writes "docs/notes.md":
      """
      # Notes
      """
    And the assistant replies "I created docs/notes.md"
    When I ask caretz "start a notes file in docs"
    Then caretz finishes successfully
    And the file "docs/notes.md" is "# Notes\n"

  # Test: TestFilesEdits (e2e/files_test.go)
  Scenario: caretz changes part of a file and leaves the rest alone
    Given a file "config.yaml" containing:
      """
      port: 8080
      host: localhost
      """
    And the assistant changes "port: 8080" to "port: 9090" in "config.yaml"
    And the assistant replies "The port is now 9090"
    When I ask caretz "change the port to 9090"
    Then caretz finishes successfully
    And the file "config.yaml" is "port: 9090\nhost: localhost\n"

  # Test: TestFilesMultiEdit (e2e/files_test.go)
  Scenario: caretz changes several places in a file in one call
    MultiEdit takes Claude Code's fields; replace_all changes every match.
    Given a file "config.yaml" containing:
      """
      port: 8080
      host: localhost
      admin_host: localhost
      """
    And the assistant uses the "MultiEdit" tool with:
      """
      {"file_path":"config.yaml","edits":[{"old_string":"port: 8080","new_string":"port: 9090"},{"old_string":"localhost","new_string":"example.com","replace_all":true}]}
      """
    And the assistant replies "Port and hosts are updated"
    When I ask caretz "move the service to example.com on port 9090"
    Then caretz finishes successfully
    And the file "config.yaml" is "port: 9090\nhost: example.com\nadmin_host: example.com\n"

  # Test: TestFilesEditRefusesTheOldFields (e2e/files_test.go)
  Scenario: an Edit call with the old field names is refused with a hint
    Saved sessions show Edit's old shape; a model that copies it is told the new fields.
    Given a file "config.yaml" containing:
      """
      port: 8080
      """
    And the assistant uses the "Edit" tool with:
      """
      {"file_path":"config.yaml","edits":[{"old_text":"port: 8080","new_text":"port: 9090"}]}
      """
    And the assistant replies "I'll retry with old_string"
    When I ask caretz "change the port to 9090"
    Then caretz finishes successfully
    And the file "config.yaml" is "port: 8080\n"
    And the tool result for "old" in the last request contains "use old_string and new_string"
