# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Asking caretz
  As a developer
  I want to ask caretz for help from my terminal
  So that it answers me and does the work in my project

  # Test: TestAskingAnswersAQuestion (e2e/asking_test.go)
  Scenario: caretz answers a question
    Given the assistant replies "Hello! How can I help?"
    When I ask caretz "say hello"
    Then caretz finishes successfully
    And caretz's answer contains "Hello! How can I help?"
    And the prompt the assistant received contains "say hello"

  # Test: TestAskingShowsVLLMReasoningInEditor (e2e/asking_test.go)
  Scenario: my editor shows the model's thinking from vLLM
    Given the assistant thinks "I can add the numbers directly."
    And in the same reply the assistant replies "The sum is 42."
    When I ask caretz "what is 19 plus 23?" from my editor
    Then caretz finishes successfully
    And the thinking my editor showed is "I can add the numbers directly."
    And caretz's answer is "The sum is 42."

  # Test: TestAskingKnowsTodaysDate (e2e/asking_test.go)
  Scenario: caretz tells the assistant today's date without a tool call
    Given the assistant replies "Today is Sunday."
    When I ask caretz "what's today's date?"
    Then caretz finishes successfully
    And caretz contacted the assistant once
    And the prompt the assistant received matches the pattern "^what's today's date\\?\\n\\n<current_date>local: \\d{4}-\\d{2}-\\d{2} [A-Z][a-z]+day \\(UTC[+-]\\d{2}:\\d{2}\\), utc: \\d{4}-\\d{2}-\\d{2}</current_date>$"
    And the instructions the assistant received contains "The latest <current_date> tag is today's date."
    And caretz's answer does not contain "<current_date>"

  # Test: TestAskingWithoutTodaysDate (e2e/asking_test.go)
  Scenario: I turn the date off for runs that must not change from day to day
    Given my caretz config is:
      """
      {"profiles": {"general": {"currentDate": false}}}
      """
    And the assistant replies "I don't know the date."
    When I ask caretz "what's today's date?"
    Then caretz finishes successfully
    And the prompt the assistant received is "what's today's date?"
    And the instructions the assistant received does not contain "<current_date>"

  # Test: TestAskingRunsACommand (e2e/asking_test.go)
  Scenario: caretz runs a command to get the work done
    Given the assistant runs:
      """
      echo hello > greeting.txt && cat greeting.txt
      """
    And the assistant replies "I wrote greeting.txt"
    When I ask caretz "create a greeting file"
    Then caretz finishes successfully
    And caretz's answer contains "I wrote greeting.txt"
    And the file "greeting.txt" is "hello\n"
    And what the assistant saw from the command contains "hello"

  # Test: TestAskingRunsMyOwnCommand (e2e/asking_test.go)
  Scenario: I can run a command myself without asking the assistant
    A prompt that starts with ! runs in the sandbox as a shell command.
    When I ask caretz "!echo hi from my shell"
    Then caretz finishes successfully
    And caretz's answer contains "hi from my shell"
    And caretz did not contact the assistant

  # Test: TestAskingTaskFromFile (e2e/asking_test.go)
  Scenario: I can give caretz a task written in a file
    Given a file "task.md" containing:
      """
      Summarize the open TODOs in this project.
      """
    And the assistant replies "There are no open TODOs"
    When I run `caretz --prompt-file task.md`
    Then caretz finishes successfully
    And caretz's answer contains "There are no open TODOs"
    And the prompt the assistant received contains "Summarize the open TODOs in this project."

  # Test: TestAskingAboutAnotherProject (e2e/asking_test.go)
  Scenario: I can point caretz at another project without changing directory
    Given a file "../other-project/README.md" containing:
      """
      The other project
      """
    And the assistant runs:
      """
      cat README.md
      """
    And the assistant replies "This is the other project"
    When I ask caretz "what is this project?" with --workspace ../other-project
    Then caretz finishes successfully
    And what the assistant saw from the command contains "The other project"
