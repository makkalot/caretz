# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Working in long conversations
  As a developer
  I want caretz to keep going when a conversation outgrows the model's context window
  So that long sessions don't stop or forget what we were doing

  # Test: TestCompactionKeepsWorking (e2e/compaction_test.go)
  Scenario: caretz summarizes the conversation and keeps working
    When the conversation no longer fits, caretz replaces older messages with a summary written by the assistant. The assistant can still use its tools afterwards.
    Given the assistant replies "The flow starts in auth.go"
    And in the same reply the assistant thinks "Check whether the middleware verifies the token."
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    And the assistant writes "test_output.txt":
      """
      compaction_e2e_passed
      """
    And the assistant replies "I wrote test_output.txt"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" and caretz compacts the conversation
    And I continue that session with "write the result to test_output.txt"
    Then caretz finishes successfully
    And the conversation the assistant received contains "<summary>\nMapped the auth flow; fixing the token check next"
    And the user message in request 3 does not contain "Check whether the middleware verifies the token."
    And the assistant's prior thinking in request 3 is ""
    And the file "test_output.txt" is "compaction_e2e_passed"
    And caretz's answer contains "I wrote test_output.txt"

  # Test: TestCompactionContextWindowFromEnvironment (e2e/compaction_test.go)
  Scenario: I set the context window size from my shell
    Given my shell has CARETZ_CONTEXT_WINDOW set to "2000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part"
    Then caretz finishes successfully
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"

  # Test: TestCompactionLongTaskKeepsRequestAndEarlierWork (e2e/compaction_test.go)
  Scenario: a long task keeps my request and our earlier work when caretz compacts mid-task
    When one task outgrows the context window, caretz writes one summary of our earlier turn and the task's older steps. My request stays, and the newest step keeps its thinking.
    Given my shell has CARETZ_CONTEXT_WINDOW set to "6000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And a large file "auth/part1.go" repeating "part 1 " 400 times
    And a large file "auth/part2.go" repeating "part 2 " 400 times
    And a large file "auth/part3.go" repeating "part 3 " 400 times
    And a large file "auth/part4.go" repeating "part 4 " 400 times
    And a large file "auth/part5.go" repeating "part 5 " 400 times
    And a large file "auth/part6.go" repeating "part 6 " 400 times
    And the assistant replies "Last time we mapped the auth flow"
    And the assistant thinks "Check part 1."
    And in the same reply the assistant reads "auth/part1.go"
    And the assistant thinks "Check part 2."
    And in the same reply the assistant reads "auth/part2.go"
    And the assistant thinks "Check part 3."
    And in the same reply the assistant reads "auth/part3.go"
    And the assistant thinks "Check part 4."
    And in the same reply the assistant reads "auth/part4.go"
    And the assistant thinks "Check part 5."
    And in the same reply the assistant reads "auth/part5.go"
    And the assistant thinks "Check part 6."
    And in the same reply the assistant reads "auth/part6.go"
    And the assistant summarizes the conversation as "Mapped the auth flow earlier; fixing the token check, read parts 1-5"
    And the assistant replies "Fixed the token check"
    When I ask caretz "what did we do last time"
    And I continue that session with "now fix the token check"
    Then caretz finishes successfully
    And caretz's answer contains "Fixed the token check"
    And caretz summarizes our earlier turn and the task's older steps in one request
    And the assistant's prior thinking in the last request is "Check part 6."
    And the conversation the assistant received contains "now fix the token check"
    And the conversation the assistant received contains "<summary>\nMapped the auth flow earlier; fixing the token check, read parts 1-5"
    And the conversation the assistant received does not contain "Last time we mapped the auth flow"
    And the conversation the assistant received does not contain "part 1 part 1"

  # Test: TestCompactionRepeatedlyInOneLongTask (e2e/compaction_test.go)
  Scenario: caretz compacts one long task again and again without losing work
    After a short earlier turn, one task outgrows the context window three times. Every compaction shrinks the context, keeps my request, and summarizes the steps it replaces, building on the summary before. No step is dropped without a summary, and none is kept word for word after it has been summarized.
    Given my shell has CARETZ_CONTEXT_WINDOW set to "6000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And a large file "auth/part1.go" repeating "part 1 " 400 times
    And a large file "auth/part2.go" repeating "part 2 " 400 times
    And a large file "auth/part3.go" repeating "part 3 " 400 times
    And a large file "auth/part4.go" repeating "part 4 " 400 times
    And a large file "auth/part5.go" repeating "part 5 " 400 times
    And a large file "auth/part6.go" repeating "part 6 " 400 times
    And a large file "auth/part7.go" repeating "part 7 " 400 times
    And a large file "auth/part8.go" repeating "part 8 " 400 times
    And a large file "auth/part9.go" repeating "part 9 " 400 times
    And a large file "auth/part10.go" repeating "part 10 " 400 times
    And a large file "auth/part11.go" repeating "part 11 " 400 times
    And a large file "auth/part12.go" repeating "part 12 " 400 times
    And a large file "auth/part13.go" repeating "part 13 " 400 times
    And a large file "auth/part14.go" repeating "part 14 " 400 times
    And a large file "auth/part15.go" repeating "part 15 " 400 times
    And a large file "auth/part16.go" repeating "part 16 " 400 times
    And the assistant replies "Last time we mapped the auth flow"
    And the assistant thinks "Check part 1."
    And in the same reply the assistant reads "auth/part1.go"
    And the assistant thinks "Check part 2."
    And in the same reply the assistant reads "auth/part2.go"
    And the assistant thinks "Check part 3."
    And in the same reply the assistant reads "auth/part3.go"
    And the assistant thinks "Check part 4."
    And in the same reply the assistant reads "auth/part4.go"
    And the assistant thinks "Check part 5."
    And in the same reply the assistant reads "auth/part5.go"
    And the assistant thinks "Check part 6."
    And in the same reply the assistant reads "auth/part6.go"
    And the assistant summarizes the conversation as "Mapped the auth flow earlier; fixing the token check, read parts 1-5"
    And the assistant thinks "Check part 7."
    And in the same reply the assistant reads "auth/part7.go"
    And the assistant thinks "Check part 8."
    And in the same reply the assistant reads "auth/part8.go"
    And the assistant thinks "Check part 9."
    And in the same reply the assistant reads "auth/part9.go"
    And the assistant thinks "Check part 10."
    And in the same reply the assistant reads "auth/part10.go"
    And the assistant thinks "Check part 11."
    And in the same reply the assistant reads "auth/part11.go"
    And the assistant summarizes the conversation as "Fixing the token check; read parts 1-10"
    And the assistant thinks "Check part 12."
    And in the same reply the assistant reads "auth/part12.go"
    And the assistant thinks "Check part 13."
    And in the same reply the assistant reads "auth/part13.go"
    And the assistant thinks "Check part 14."
    And in the same reply the assistant reads "auth/part14.go"
    And the assistant thinks "Check part 15."
    And in the same reply the assistant reads "auth/part15.go"
    And the assistant thinks "Check part 16."
    And in the same reply the assistant reads "auth/part16.go"
    And the assistant summarizes the conversation as "Fixing the token check; read parts 1-15"
    And the assistant replies "Fixed the token check"
    When I ask caretz "what did we do last time"
    And I continue that session with "now fix the token check"
    Then caretz asked for three summaries, each building on the one before
    And every request after a compaction still has my request
    And each compaction shrinks the context
    And every step caretz stops sending was summarized first, and no summarized step is still sent
    And caretz finishes successfully
    And caretz's answer contains "Fixed the token check"
    And the assistant's prior thinking in the last request is "Check part 16."
    And the conversation the assistant received contains "<summary>\nFixing the token check; read parts 1-15"

  # Test: TestCompactionAlsoCutsALongTaskWhenEarlierTurnsWereEnough (e2e/compaction_test.go)
  Scenario: caretz also summarizes a long task when folding in earlier turns would only buy a few steps
    A big earlier turn and a long task fill the window. Summarizing the earlier turn alone would get under the limit, but the task is already longer than the recent history caretz keeps, so the window would fill again within a few steps. caretz writes one summary of the earlier turn and the task's older steps.
    Given my shell has CARETZ_CONTEXT_WINDOW set to "6000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1000"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And a large file "notes/history.md" repeating "history " 1200 times
    And a large file "auth/part1.go" repeating "part 1 " 400 times
    And a large file "auth/part2.go" repeating "part 2 " 400 times
    And a large file "auth/part3.go" repeating "part 3 " 400 times
    And a large file "auth/part4.go" repeating "part 4 " 400 times
    And the assistant reads "notes/history.md"
    And the assistant replies "Last time we mapped the auth flow"
    And the assistant thinks "Check part 1."
    And in the same reply the assistant reads "auth/part1.go"
    And the assistant thinks "Check part 2."
    And in the same reply the assistant reads "auth/part2.go"
    And the assistant thinks "Check part 3."
    And in the same reply the assistant reads "auth/part3.go"
    And the assistant thinks "Check part 4."
    And in the same reply the assistant reads "auth/part4.go"
    And the assistant summarizes the conversation as "Mapped the auth flow earlier; fixing the token check, read the first parts"
    And the assistant replies "Fixed the token check"
    When I ask caretz "what did we do last time"
    And I continue that session with "now fix the token check"
    Then caretz summarizes the earlier turn and the task's older steps in one request
    And each compaction shrinks the context
    And every step caretz stops sending was summarized first, and no summarized step is still sent
    And caretz finishes successfully
    And caretz's answer contains "Fixed the token check"
    And the conversation the assistant received contains "now fix the token check"
    And the conversation the assistant received does not contain "history history"

  # Test: TestCompactionKeepsTheGoalAfterIStopAndContinue (e2e/compaction_test.go)
  Scenario: the task's goal survives compaction after I stop caretz and type continue
    I stop a long task and type "continue", and the task keeps growing. Each summary builds on the one before, so my original request is never reduced to the word "continue".
    Given my shell has CARETZ_CONTEXT_WINDOW set to "6000"
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And a large file "auth/part1.go" repeating "part 1 " 400 times
    And a large file "auth/part2.go" repeating "part 2 " 400 times
    And a large file "auth/part3.go" repeating "part 3 " 400 times
    And a large file "auth/part4.go" repeating "part 4 " 400 times
    And a large file "auth/part5.go" repeating "part 5 " 400 times
    And a large file "auth/part6.go" repeating "part 6 " 400 times
    And a large file "auth/part7.go" repeating "part 7 " 400 times
    And a large file "auth/part8.go" repeating "part 8 " 400 times
    And a large file "auth/part9.go" repeating "part 9 " 400 times
    And a large file "auth/part10.go" repeating "part 10 " 400 times
    And a large file "auth/part11.go" repeating "part 11 " 400 times
    And a large file "auth/part12.go" repeating "part 12 " 400 times
    And the assistant thinks "Check part 1."
    And in the same reply the assistant reads "auth/part1.go"
    And the assistant thinks "Check part 2."
    And in the same reply the assistant reads "auth/part2.go"
    And the assistant thinks "Check part 3."
    And in the same reply the assistant reads "auth/part3.go"
    And the assistant thinks "Check part 4."
    And in the same reply the assistant reads "auth/part4.go"
    And the assistant thinks "Check part 5."
    And in the same reply the assistant reads "auth/part5.go"
    And the assistant thinks "Check part 6."
    And in the same reply the assistant reads "auth/part6.go"
    And the assistant summarizes the conversation as "Fixing the token check; read parts 1-5"
    And the assistant is still working when caretz is killed
    And the assistant thinks "Check part 7."
    And in the same reply the assistant reads "auth/part7.go"
    And the assistant thinks "Check part 8."
    And in the same reply the assistant reads "auth/part8.go"
    And the assistant thinks "Check part 9."
    And in the same reply the assistant reads "auth/part9.go"
    And the assistant thinks "Check part 10."
    And in the same reply the assistant reads "auth/part10.go"
    And the assistant thinks "Check part 11."
    And in the same reply the assistant reads "auth/part11.go"
    And the assistant summarizes the conversation as "Fixing the token check; read parts 1-10"
    And the assistant thinks "Check part 12."
    And in the same reply the assistant reads "auth/part12.go"
    And the assistant replies "Fixed the token check"
    When I ask caretz "now fix the token check" and caretz is killed mid-run
    And I repair that session
    And I continue that session with "continue"
    Then caretz finishes successfully
    And caretz's answer contains "Fixed the token check"
    And after I continue, one summary carries my original request, the earlier summary, and the continued task's older steps
    And the assistant's prior thinking in the last request is "Check part 11.Check part 12."
    And the conversation the assistant received contains "continue"
    And the conversation the assistant received contains "<summary>\nFixing the token check; read parts 1-10"
    And the conversation the assistant received does not contain "part 1 part 1"
    And the conversation the assistant received does not contain "part 10 part 10"

  # Test: TestCompactionAtTheLocalServersContextWindow (e2e/compaction_test.go)
  Scenario: caretz compacts at the context window my local server reports
    My local llama.cpp server runs with a 2000-token context window and reports it as n_ctx at /props. I run caretz models --refresh to cache that window, and caretz compacts once the conversation outgrows it.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my caretz config is:
      """
      {"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I run `caretz models --refresh`
    And I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz asked my server for its context window
    And caretz's error output contains "ctx=2000 (server)"
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"

  # Test: TestConfiguredContextWindowBeatsTheLocalServer (e2e/compaction_test.go)
  Scenario: my configured context window wins over the one my local server reports
    I refresh the cache from my local server, which reports a 2000-token context window. My configured limit.context of 1000000 still takes precedence.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my caretz config is:
      """
      {
        "provider": {
          "local": {
            "options": {"baseURL": "$MODEL_SERVER"},
            "models": {"fake-model": {"limit": {"context": 1000000}}}
          }
        }
      }
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I run `caretz models --refresh`
    And I ask caretz "map the authentication flow" with -model local/fake-model
    And I continue that session with "now fix the riskiest part" with -model local/fake-model -v
    Then caretz finishes successfully
    And caretz asked my server for its context window
    And caretz's error output contains "ctx=1000000 (config)"
    And caretz contacted the assistant 2 times
    And caretz's answer contains "I'll start with the token check"

  # Test: TestNoModelDiscoveryIgnoresCachedContextWindow (e2e/compaction_test.go)
  Scenario: --no-model-discovery ignores my local server's cached context window
    I refresh the cache from my local server, which reports a 2000-token context window. With --no-model-discovery, caretz uses its 200000-token fallback and the conversation fits without compaction.
    Given my local model server reports a 2000-token context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my caretz config is:
      """
      {"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I run `caretz models --refresh`
    And I ask caretz "map the authentication flow" with --no-model-discovery
    And I continue that session with "now fix the riskiest part" with --no-model-discovery -v
    Then caretz finishes successfully
    And caretz asked my server for its context window
    And caretz's error output contains "ctx=200000 (fallback)"
    And caretz contacted the assistant 2 times
    And caretz's answer contains "I'll start with the token check"

  # Test: TestContextSizeErrorTeachesCaretzTheWindow (e2e/compaction_test.go)
  Scenario: caretz remembers the context window from my local server's context-size error
    I have no cached context window, so caretz starts with its 200k default. When the server rejects a request for exceeding its 2000-token window, caretz remembers that limit, and my next sessions compact once the conversation outgrows it.
    Given my local model server does not report its context window
    And my shell has CARETZ_RESERVED_TOKENS set to "100"
    And my shell has CARETZ_KEEP_RECENT_TOKENS set to "1"
    And my shell has CARETZ_SUMMARY_TOKENS set to "100"
    And my local model server rejects the next request for exceeding its 2000-token context window
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    And the assistant summarizes the conversation as "Mapped the auth flow; fixing the token check next"
    When I ask caretz "summarize every file in the repository"
    And I ask caretz "map the authentication flow"
    And I continue that session with "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz's error output contains "ctx=2000 (server)"
    And caretz did not ask my server for its context window
    And caretz compacted the conversation
    And caretz's answer contains "I'll start with the token check"

  # Test: TestModelsRefreshPicksUpANewContextWindow (e2e/compaction_test.go)
  Scenario: caretz models --refresh picks up my local server's new context window
    caretz keeps using my local server's cached context window between refreshes. After I restart the server with a smaller window, caretz models --refresh asks again, so my next run uses the new window right away.
    Given my local model server reports a 4000-token context window
    And my caretz config is:
      """
      {
        "provider": {
          "local": {"options": {"baseURL": "$MODEL_SERVER"}}
        }
      }
      """
    And the assistant replies "The flow starts in auth.go"
    And the assistant replies "I'll start with the token check"
    When I run `caretz models --refresh`
    And I ask caretz "map the authentication flow" with -v
    And my local model server restarts with a 2000-token context window
    And I run `caretz models --refresh`
    And I ask caretz "now fix the riskiest part" with -v
    Then caretz finishes successfully
    And caretz's error output contains "ctx=2000 (server)"
    And caretz's answer contains "I'll start with the token check"

  # Test: TestModelsSlashCommandShowsTheContextWindow (e2e/compaction_test.go)
  Scenario: /models shows the context window caretz uses and where it came from
    I want to know which context window caretz compacts at. /models prints it with its source: my config, my local server, or caretz's fallback.
    Given my local model server reports a 2000-token context window
    And my caretz config is:
      """
      {"provider":{"local":{"options":{"baseURL":"$MODEL_SERVER"}}}}
      """
    When I run `caretz models --refresh`
    And I ask caretz "/models"
    Then caretz finishes successfully
    And caretz did not contact the assistant
    And caretz's answer contains "context window 2000 tokens (server)"
