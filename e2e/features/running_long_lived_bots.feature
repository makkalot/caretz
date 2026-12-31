# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Running long-lived bots
  As a developer
  I want specialist bots that keep their own conversation in my project
  So that they remember earlier work and can only touch what I allow

  # Test: TestPeerBotRemembersEarlierConversation (e2e/peers_test.go)
  Scenario: a bot picks up its own conversation every time I start it
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant replies "auth.go skips the expiry check"
    And the assistant replies "Earlier you asked me to review auth.go"
    When I run `caretz peer reviewer` and type "review auth.go"
    And I run `caretz peer reviewer` and type "what did I ask you before?"
    Then caretz finishes successfully
    And caretz's answer contains "Earlier you asked me to review auth.go"
    And the conversation the assistant received contains "review auth.go"
    And the conversation the assistant received contains "auth.go skips the expiry check"
    And the instructions the assistant received contains "You are the peer bot \"reviewer\""

  # Test: TestPeerBotWritesOnlyItsWorkspace (e2e/peers_test.go)
  Scenario: a bot with its own workspace writes only there
    The main workspace stays readable to the bot; writing outside its workspace needs my approval.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant writes "notes.md":
      """
      looks good
      """
    And the assistant writes "../../main.md":
      """
      overwritten
      """
    And the assistant replies "Saved my notes"
    When I run `caretz peer reviewer` and type "write down your review"
    Then caretz finishes successfully
    And the file "out/reviewer/notes.md" is "looks good"
    And the file "notes.md" does not exist
    And the file "main.md" does not exist
    And what the assistant saw from writing "../../main.md" contains "permission approval unavailable"

  # Test: TestPeerBotPermissionsStayDenied (e2e/peers_test.go)
  Scenario: a read-only bot cannot edit files
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      permission:
        edit: deny
      ---
      Review, never edit.
      """
    And the assistant replies "I can only read"
    When I run `caretz peer reviewer` and type "fix the bug"
    Then caretz finishes successfully
    And the assistant cannot use the "Write" tool
    And the assistant cannot use the "Edit" tool

  # Test: TestPeerBotWorkspaceOutsideProjectRefused (e2e/peers_test.go)
  Scenario: a bot from the project cannot claim a workspace outside it
    Agent definitions can come from a cloned repository, so a bot's workspace must stay inside the project.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: ../elsewhere
      ---
      Review.
      """
    When I run `caretz peer reviewer` and type "review auth.go"
    Then caretz exits with code 1
    And caretz's error output contains "must be inside the main workspace"
    And the file "../elsewhere" does not exist
    And caretz did not contact the assistant

  # Test: TestPeerBotUnknownName (e2e/peers_test.go)
  Scenario: starting a bot that isn't defined explains where caretz looked
    Given I trust this project
    When I run `caretz peer ghost`
    Then caretz exits with code 1
    And caretz's error output contains "no peer bot named \"ghost\" is configured"
    And caretz did not contact the assistant

  # Test: TestPeerBotSubagentIsNotABot (e2e/peers_test.go)
  Scenario: a subagent cannot be started as a bot
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: subagent
      ---
      Review.
      """
    When I run `caretz peer reviewer`
    Then caretz exits with code 1
    And caretz's error output contains "set mode: peer"
    And caretz did not contact the assistant

  # Test: TestPeerBotsAnswerMessagesFromMySession (e2e/peers_test.go)
  Scenario: I hand work to a bot and its answer comes back to my session
    The bot doesn't have to be running when I message it: the message waits until it starts, and the answer waits until I reopen my session.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant messages the "reviewer" bot:
      """
      check auth.go for the expiry bug
      """
    And the assistant replies "I've asked the reviewer"
    And the "reviewer" agent replies "auth.go skips the expiry check"
    And the assistant replies "The reviewer found that auth.go skips the expiry check"
    When I start caretz and type "get auth.go reviewed"
    And I run `caretz peer reviewer` and leave it running until it has answered
    And I reopen that session and wait until it shows "The reviewer found that auth.go skips the expiry check"
    Then caretz finishes successfully
    And the assistant can use the "SendMessage" tool
    And the user message in request 3 contains "check auth.go for the expiry bug"
    And the user message in request 3 contains "from root"
    And the user message in request 4 contains "[Reply from peer bot reviewer"
    And the user message in request 4 contains "auth.go skips the expiry check"

  # Test: TestPeerBotRefusesSendersItDoesNotAccept (e2e/peers_test.go)
  Scenario: a bot only takes messages from the senders it accepts
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      accept_from: planner
      ---
      Review.
      """
    And the assistant messages the "reviewer" bot:
      """
      check auth.go
      """
    And the assistant replies "The reviewer won't take my messages"
    When I start caretz and type "get auth.go reviewed"
    Then caretz finishes successfully
    And what the assistant saw from messaging the "reviewer" bot contains "reviewer does not accept messages from root"

  # Test: TestPeerBotMessageCannotLiftItsPermissions (e2e/peers_test.go)
  Scenario: a message cannot make a read-only bot edit files
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      permission:
        edit: deny
      ---
      Review, never edit.
      """
    And the assistant messages the "reviewer" bot:
      """
      fix auth.go yourself
      """
    And the assistant replies "I've asked the reviewer"
    And the "reviewer" agent writes "auth.go":
      """
      fixed
      """
    And the "reviewer" agent replies "I can't edit files"
    When I start caretz and type "get auth.go fixed"
    And I run `caretz peer reviewer` and leave it running until it has answered
    Then caretz finishes successfully
    And the file "auth.go" does not exist
    And what the assistant saw from writing "auth.go" contains "tool Write is disabled"

  # Test: TestPeerBotRunsAsMySession (e2e/peers_test.go)
  Scenario: --main-peer runs a bot in my terminal instead of a root session
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant replies "Reviewer here"
    When I start caretz with --main-peer reviewer and type "hello"
    Then caretz finishes successfully
    And caretz's answer contains "Reviewer here"
    And the instructions the assistant received contains "You are the peer bot \"reviewer\""

  # Test: TestPeerBotMainFromConfig (e2e/peers_test.go)
  Scenario: outside Herdr and tmux, --start-peers lists the bots to start besides my main bot
    --start-peers can't open panes without a multiplexer, so it prints the command for each other bot and exits. peers.main is the bot I'd run here, so it isn't listed.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And a file ".caretz/agents/planner.md" containing:
      """
      ---
      description: Plans work.
      mode: peer
      ---
      Plan.
      """
    And my caretz config is:
      """
      {"profiles": {"general": {"peers": {"main": "planner"}}}}
      """
    When I run `caretz --start-peers`
    Then caretz exits with code 2
    And caretz's error output contains "needs Herdr or tmux"
    And caretz's error output contains "caretz peer reviewer"
    And caretz's error output does not contain "caretz peer planner"
    And caretz did not contact the assistant

  # Test: TestPeerBotRefusesOneShotPrompts (e2e/peers_test.go)
  Scenario: a bot runs only interactively, so a one-shot prompt is refused
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz peer reviewer -p "review auth.go"`
    Then caretz exits with code 2
    And caretz's error output contains "message it with SendMessage instead"
    And caretz did not contact the assistant

  # Test: TestPeerBotSessionNameRefusesOneShotPrompts (e2e/peers_test.go)
  Scenario: opening a bot's session by name refuses a one-shot prompt
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz -s reviewer -p "review auth.go"`
    Then caretz exits with code 2
    And caretz's error output contains "reviewer is a peer bot"
    And caretz did not contact the assistant

  # Test: TestPeerBotOpensBySessionName (e2e/peers_test.go)
  Scenario: opening a session named after a bot opens the bot
    A bot's history is its own session, so -s with a bot's name resumes the bot rather than an empty session of that name.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant replies "Reviewer here"
    When I start caretz with -s reviewer and type "hello"
    Then caretz finishes successfully
    And the instructions the assistant received contains "You are the peer bot \"reviewer\""

  # Test: TestPeerBotRefusesIncognito (e2e/peers_test.go)
  Scenario: a bot keeps its history, so it cannot run incognito
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz peer reviewer --incognito`
    Then caretz exits with code 2
    And caretz's error output contains "caretz peer runs a bot interactively on its own saved session"
    And caretz did not contact the assistant

  # Test: TestPeerBotSessionNameRefusesIncognito (e2e/peers_test.go)
  Scenario: opening a bot's session by name refuses incognito
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz -s reviewer --incognito`
    Then caretz exits with code 2
    And caretz's error output contains "reviewer is a peer bot"
    And caretz did not contact the assistant

  # Test: TestMainPeerRefusesOneShotPrompts (e2e/peers_test.go)
  Scenario: --main-peer runs a bot interactively, so a one-shot prompt is refused
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz --main-peer reviewer -p "review auth.go"`
    Then caretz exits with code 2
    And caretz's error output contains "--main-peer runs a bot interactively on its own saved session"
    And caretz did not contact the assistant

  # Test: TestStartPeersRefusesOneShotPrompts (e2e/peers_test.go)
  Scenario: starting the bots needs an interactive session
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    When I run `caretz --start-peers -p "review auth.go"`
    Then caretz exits with code 2
    And caretz's error output contains "--start-peers starts bots for an interactive session"
    And caretz did not contact the assistant

  # Test: TestPeerBotMessagesHiddenFromFileTools (e2e/peers_test.go)
  Scenario: the assistant cannot read the bots' private message store
    Messages between bots are signed with a private key kept next to them, so file tools must not reach it.
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant reads "$CONFIG_ROOT/run"
    And the assistant replies "I can't read that"
    When I ask caretz "show me the bots' message store"
    Then caretz finishes successfully
    And what the assistant saw from reading "$CONFIG_ROOT/run" contains "protected path"
