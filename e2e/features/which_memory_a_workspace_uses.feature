# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Which memory a workspace uses
  As a developer
  I want every folder of one project to share its memory, and different projects never to
  So that caretz remembers my project wherever I start it, without mixing projects up

  # Test: TestMemoryPlaces/a_second_session_at_the_root_of_a_git_repository_starts_with_what_the_first_saved/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a second session at the root of a git repository starts with what the first saved, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "."
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_second_session_at_the_root_of_a_git_repository_starts_with_what_the_first_saved/with_--config-root (e2e/memory_places_test.go)
  Scenario: a second session at the root of a git repository starts with what the first saved, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "."
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_session_in_a_subfolder_of_a_git_repository_shares_the_repository's_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a session in a subfolder of a git repository shares the repository's memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "internal"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_session_in_a_subfolder_of_a_git_repository_shares_the_repository's_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a session in a subfolder of a git repository shares the repository's memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "internal"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_linked_git_worktree_shares_the_main_checkout's_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a linked git worktree shares the main checkout's memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "caretz-worktrees/feat" is a git worktree of "caretz"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz-worktrees/feat"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_linked_git_worktree_shares_the_main_checkout's_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a linked git worktree shares the main checkout's memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "caretz-worktrees/feat" is a git worktree of "caretz"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz-worktrees/feat"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_subfolder_of_a_linked_git_worktree_shares_the_main_checkout's_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a subfolder of a linked git worktree shares the main checkout's memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "caretz-worktrees/feat" is a git worktree of "caretz"
    And a folder "caretz-worktrees/feat/internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz-worktrees/feat/internal"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_subfolder_of_a_linked_git_worktree_shares_the_main_checkout's_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a subfolder of a linked git worktree shares the main checkout's memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "caretz-worktrees/feat" is a git worktree of "caretz"
    And a folder "caretz-worktrees/feat/internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz-worktrees/feat/internal"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/what_a_session_in_a_subfolder_saves_is_the_repository's_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: what a session in a subfolder saves is the repository's memory, config in my home folder
    Another caretz session started in a subfolder, such as one an agent spawns there, saves to and recalls from the same memory as the repository root.
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "internal"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "."
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/what_a_session_in_a_subfolder_saves_is_the_repository's_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: what a session in a subfolder saves is the repository's memory, config with --config-root
    Another caretz session started in a subfolder, such as one an agent spawns there, saves to and recalls from the same memory as the repository root.
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "internal"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "."
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_folder_whose_.git_file_only_claims_to_be_a_worktree_keeps_its_own_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a folder whose .git file only claims to be a worktree keeps its own memory, config in my home folder
    The repository must point back at a worktree, so a cloned project can't ship a .git file that reads another project's memory.
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "feat" is a git worktree of "caretz"
    And a file "clone/.git" containing:
      """
      gitdir: ../caretz/.git/worktrees/feat
      """
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "clone"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_folder_whose_.git_file_only_claims_to_be_a_worktree_keeps_its_own_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a folder whose .git file only claims to be a worktree keeps its own memory, config with --config-root
    The repository must point back at a worktree, so a cloned project can't ship a .git file that reads another project's memory.
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And "feat" is a git worktree of "caretz"
    And a file "clone/.git" containing:
      """
      gitdir: ../caretz/.git/worktrees/feat
      """
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "clone"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_folder_outside_git_keeps_its_memory_between_sessions/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a folder outside git keeps its memory between sessions, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a folder "notes"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "notes"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "notes"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_folder_outside_git_keeps_its_memory_between_sessions/with_--config-root (e2e/memory_places_test.go)
  Scenario: a folder outside git keeps its memory between sessions, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a folder "notes"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "notes"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "notes"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_subfolder_of_a_folder_outside_git_has_its_own_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a subfolder of a folder outside git has its own memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a folder "notes/2026"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "notes"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "notes/2026"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_subfolder_of_a_folder_outside_git_has_its_own_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a subfolder of a folder outside git has its own memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a folder "notes/2026"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "notes"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "notes/2026"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_plain_folder_inside_a_git_repository_is_part_of_the_repository/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a plain folder inside a git repository is part of the repository, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "workspaces/x"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "workspaces/x"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_plain_folder_inside_a_git_repository_is_part_of_the_repository/with_--config-root (e2e/memory_places_test.go)
  Scenario: a plain folder inside a git repository is part of the repository, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "workspaces/x"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "workspaces/x"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_separate_repository_nested_inside_another_has_its_own_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a separate repository nested inside another has its own memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And the folder "vendor/foo" is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "vendor/foo"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_separate_repository_nested_inside_another_has_its_own_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a separate repository nested inside another has its own memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And the folder "vendor/foo" is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "vendor/foo"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_git_submodule_has_its_own_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a git submodule has its own memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And the folder "lib" is a git repository
    And "caretz" has "lib" as a git submodule at "libs/lib"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz/libs/lib"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_git_submodule_has_its_own_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a git submodule has its own memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And the folder "lib" is a git repository
    And "caretz" has "lib" as a git submodule at "libs/lib"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "caretz/libs/lib"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_repository_opened_through_a_symbolic_link_shares_its_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a repository opened through a symbolic link shares its memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "src/caretz" is a git repository
    And "code" is a link to "src"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "src/caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "code/caretz"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_repository_opened_through_a_symbolic_link_shares_its_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a repository opened through a symbolic link shares its memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "src/caretz" is a git repository
    And "code" is a link to "src"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "src/caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "code/caretz"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPlaces/two_clones_of_one_repository_keep_separate_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: two clones of one repository keep separate memory, config in my home folder
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "origin" is a git repository
    And "a" is a clone of "origin"
    And "b" is a clone of "origin"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "a"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "b"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/two_clones_of_one_repository_keep_separate_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: two clones of one repository keep separate memory, config with --config-root
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "origin" is a git repository
    And "a" is a clone of "origin"
    And "b" is a clone of "origin"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "a"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "b"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_repository_moved_to_another_folder_starts_with_empty_memory/in_my_home_folder (e2e/memory_places_test.go)
  Scenario: a repository moved to another folder starts with empty memory, config in my home folder
    Memory is keyed by where the project is, so after a move I take the memory folder along with `caretz memory path`.
    Given caretz keeps its config in my home folder, with no --config-root
    And a file "~/.config/caretz/config.json" containing:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I move "caretz" to "cz"
    And I work in "cz"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryPlaces/a_repository_moved_to_another_folder_starts_with_empty_memory/with_--config-root (e2e/memory_places_test.go)
  Scenario: a repository moved to another folder starts with empty memory, config with --config-root
    Memory is keyed by where the project is, so after a move I take the memory folder along with `caretz memory path`.
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "caretz" is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "caretz"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I move "caretz" to "cz"
    And I work in "cz"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryGitCeilingStopsRepositoryDiscovery (e2e/memory_places_test.go)
  Scenario: a git discovery ceiling keeps a subfolder's memory separate, config with --config-root
    My shell sets GIT_CEILING_DIRECTORIES to the repository root.
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "workspaces/x"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "."
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "workspaces/x"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryConfigRootKeepsProjectsApart (e2e/memory_places_test.go)
  Scenario: two workspaces that share a config root keep separate memory, config with --config-root
    A config root only changes where memory is kept; each project still gets its own.
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a folder "a"
    And a folder "b"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "a"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "b"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryConfigRootFromEnvironmentKeepsProjectsApart (e2e/memory_places_test.go)
  Scenario: two repositories keep separate memory when CARETZ_CONFIG_ROOT is set in my shell
    Given caretz keeps its config in my home folder, with no --config-root
    And my shell has CARETZ_CONFIG_ROOT set to "$CONFIG_ROOT"
    And my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "a" is a git repository
    And the folder "b" is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I work in "a"
    And I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "b"
    And I ask caretz "how do we deploy?" with --memory
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in the last request does not contain "Deploys go through the release bot."

  # Test: TestMemoryConfigRootHoldsProjectFolders (e2e/memory_places_test.go)
  Scenario: a config root keeps each project's memory in its own folder
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    When I ask caretz "remember that deploys go through the release bot" with --memory
    And I run `caretz memory path --project`
    Then caretz finishes successfully
    And caretz's answer contains "config-root/memory/projects/"
    And the project's memory file "memory.md" contains "Deploys go through the release bot."

  # Test: TestMemoryPeerBotApartFromProject (e2e/memory_places_test.go)
  Scenario: what a peer bot saves stays out of the project's memory and comes back to the bot
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      ---
      Review changes carefully.
      """
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    And the assistant replies "Reviewer here"
    When I start caretz with --main-peer reviewer --memory and type "remember that deploys go through the release bot"
    And I ask caretz "how do we deploy?" with --memory
    And I start caretz with --main-peer reviewer --memory and type "how do we deploy?"
    Then caretz finishes successfully
    And the tool result for "call_1" in request 2 contains "Saved to project memory"
    And the system prompt in request 3 does not contain "Deploys go through the release bot."
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryPeerBotSameFromWorktreeAndSubfolder (e2e/memory_places_test.go)
  Scenario: a peer bot has the same memory from a worktree or a subfolder of the project
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And a file "../config-root/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      ---
      Review changes carefully.
      """
    And the folder "caretz" is a git repository
    And "feat" is a git worktree of "caretz"
    And a folder "caretz/internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "From the worktree"
    And the assistant replies "From the subfolder"
    When I work in "caretz"
    And I start caretz with --main-peer reviewer --memory and type "remember that deploys go through the release bot"
    And I work in "feat"
    And I start caretz with --main-peer reviewer --memory and type "how do we deploy?"
    And I work in "caretz/internal"
    And I start caretz with --main-peer reviewer --memory and type "how do we deploy?"
    Then caretz finishes successfully
    And the system prompt in request 3 contains "Deploys go through the release bot."
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryConfinedPeerBotUsesTheProjectsFolder (e2e/memory_places_test.go)
  Scenario: a peer bot confined to a subfolder keeps its memory with the project
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Reviews changes.
      mode: peer
      workspace: out/reviewer
      ---
      Review changes carefully.
      """
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    When I start caretz with --main-peer reviewer --memory and type "remember that deploys go through the release bot"
    And I run `caretz memory show --peer reviewer --project`
    Then caretz finishes successfully
    And caretz's answer contains "Deploys go through the release bot."
    And the project's memory file "peers/reviewer/memory.md" contains "Deploys go through the release bot."
    And the project's memory file "memory.md" does not exist

  # Test: TestMemoryEditorInSubfolder (e2e/memory_places_test.go)
  Scenario: an editor that opens a subfolder of the repository gets the repository's memory
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "internal"
    And I ask caretz "how do we deploy?" from my editor with `caretz acp --memory`
    Then the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryIncognitoInSubfolderReads (e2e/memory_places_test.go)
  Scenario: an incognito session in a subfolder reads the repository's memory
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    And the assistant replies "Done"
    When I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "internal"
    And I ask caretz "how do we deploy?" with --memory --incognito
    Then caretz finishes successfully
    And the system prompt in the last request contains "Deploys go through the release bot."

  # Test: TestMemoryShowInSubfolder (e2e/memory_places_test.go)
  Scenario: caretz memory show in a subfolder shows what a session there would use
    Given my caretz config is:
      """
      {"profiles": {"general": {"memory": {"review": {"enabled": false}}}}}
      """
    And the folder "." is a git repository
    And a folder "internal"
    And the assistant uses the "Memory" tool with:
      """
      {"action":"add","target":"project","section":"Facts","text":"Deploys go through the release bot."}
      """
    And the assistant replies "Saved"
    When I ask caretz "remember that deploys go through the release bot" with --memory
    And I work in "internal"
    And I run `caretz memory show --project`
    Then caretz finishes successfully
    And caretz's answer contains "Deploys go through the release bot."
