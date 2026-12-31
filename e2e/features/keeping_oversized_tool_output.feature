# Generated from the Go tests in e2e/ by `make e2e-features`. Do not edit.
Feature: Keeping oversized tool output
  As a developer
  I want caretz to keep long tool results available
  So that the assistant can inspect details beyond the preview

  # Test: TestSavedToolOutputInPlanAndSubagent (e2e/tool_output_test.go)
  Scenario: the assistant and a subagent can inspect saved output in plan mode
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Inspect reports
      mode: subagent
      ---
      Read the report and summarize it.
      """
    And the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the assistant uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the assistant runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the assistant hands "inspect the saved report" to the "reviewer" agent
    And the "reviewer" agent uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the "reviewer" agent uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the "reviewer" agent runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the "reviewer" agent replies "I inspected the saved report."
    And the assistant replies "Finished checking the report."
    When I ask caretz "Inspect the report, then delegate another review." with --plan
    Then caretz finishes successfully
    And the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "report" in request 2 contains "/.caretz/tool-output/"
    And the tool result for "report" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "needle only in the middle"
    And the tool result for "search" in request 3 contains "needle only in the middle"
    And the tool result for "shell" in request 3 contains "needle only in the middle"
    And the tool result for "child-page" in request 5 contains "needle only in the middle"
    And the tool result for "child-search" in request 5 contains "needle only in the middle"
    And the tool result for "child-shell" in request 5 contains "needle only in the middle"

  # Test: TestSavedToolOutputInNormalModeAndSubagent (e2e/tool_output_test.go)
  Scenario: the assistant and a subagent can inspect saved output in normal mode
    Given I trust this project
    And a file ".caretz/agents/reviewer.md" containing:
      """
      ---
      description: Inspect reports
      mode: subagent
      ---
      Read the report and summarize it.
      """
    And the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the assistant uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the assistant runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the assistant hands "inspect the saved report" to the "reviewer" agent
    And the "reviewer" agent uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And in the same reply the "reviewer" agent uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle","path":"$SAVED_REPORT"}
      """
    And in the same reply the "reviewer" agent runs:
      """
      sed -n '2001p' "$SAVED_REPORT"
      """
    And the "reviewer" agent replies "I inspected the saved report."
    And the assistant replies "Finished checking the report."
    When I ask caretz "Inspect the report, then delegate another review."
    Then caretz finishes successfully
    And the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "report" in request 2 contains "/.caretz/tool-output/"
    And the tool result for "report" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "needle only in the middle"
    And the tool result for "search" in request 3 contains "needle only in the middle"
    And the tool result for "shell" in request 3 contains "needle only in the middle"
    And the tool result for "child-page" in request 5 contains "needle only in the middle"
    And the tool result for "child-search" in request 5 contains "needle only in the middle"
    And the tool result for "child-shell" in request 5 contains "needle only in the middle"

  # Test: TestProjectSearchLeavesOutSavedToolOutput (e2e/tool_output_test.go)
  Scenario: searching my project without ripgrep installed doesn't find the assistant's own saved output
    Commands find only the programs in the tools folder, so this also holds where ripgrep is installed.
    Given a file "notes.txt" containing:
      """
      the needle only in the middle of my notes
      """
    And a file "tools/awk" containing:
      """
      #!/bin/sh
      exec /usr/bin/awk "$@"
      """
    And a file "tools/grep" containing:
      """
      #!/bin/sh
      exec /usr/bin/grep "$@"
      """
    And the assistant runs:
      """
      /bin/chmod +x tools/awk tools/grep; command -v rg || echo no ripgrep
      """
    And the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant uses the "Grep" tool with:
      """
      {"pattern":"needle only in the middle"}
      """
    And the assistant replies "Your notes mention the needle."
    When I ask caretz "Make the report, then find the needle in my project." with --sandbox-env PATH=tools
    Then caretz finishes successfully
    And the tool result for "ripgrep" in request 2 contains "no ripgrep"
    And the tool result for "report" in request 3 contains "Full output: "
    And the tool result for "search" in request 4 contains "notes.txt"
    And the tool result for "search" in request 4 does not contain "tool-output"

  # Test: TestOldSavedToolOutputIsDeleted (e2e/tool_output_test.go)
  Scenario: saved output is deleted after seven days
    Given a file ".caretz/tool-output/earlier-session/Bash-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.txt" last changed 8 days ago containing:
      """
      old report
      """
    And a file ".caretz/tool-output/earlier-session/Bash-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.txt" last changed 6 days ago containing:
      """
      recent report
      """
    And the assistant replies "Hello"
    When I ask caretz "say hello"
    Then caretz finishes successfully
    And the file ".caretz/tool-output/earlier-session/Bash-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.txt" does not exist
    And the file ".caretz/tool-output/earlier-session/Bash-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb.txt" is "recent report"

  # Test: TestSavedToolOutputSaysWhenItIsIncomplete (e2e/tool_output_test.go)
  Scenario: the assistant is told when saved output is cut short
    Caretz captures at most 1 MiB of a command's output.
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=0; i<60000; i++) print "ordinary output row" }'
      """
    And the assistant replies "The saved output is incomplete."
    When I ask caretz "Inspect the huge report."
    Then caretz finishes successfully
    And the tool result for "huge" in request 2 contains "Full output: "
    And the tool result for "huge" in request 2 contains "The saved file is incomplete (sandbox 1 MiB capture limit)."

  # Test: TestSavedToolOutputQuotingTheNoticeIsComplete (e2e/tool_output_test.go)
  Scenario: saved output that only quotes the cut-off notice is not called incomplete
    Source code or a log may mention the notice; only one at the start of a line counts.
    Given the assistant runs:
      """
      awk 'BEGIN { print "const notice = \"[output truncated - exceeded 1MB limit]\""; for (i=0; i<5000; i++) print "ordinary output row" }'
      """
    And the assistant replies "The saved output is complete."
    When I ask caretz "Inspect the source listing."
    Then caretz finishes successfully
    And the tool result for "quote" in request 2 contains "Full output: "
    And the tool result for "quote" in request 2 contains "[output truncated - exceeded 1MB limit]"
    And the tool result for "quote" in request 2 does not contain "The saved file is incomplete"

  # Test: TestWebFetchReadsSVGAsText (e2e/tool_output_test.go)
  Scenario: WebFetch shows an SVG image as text
    Given a website "files.test" serving "image/svg+xml" content:
      """
      <svg xmlns="http://www.w3.org/2000/svg"><text>Deploy pipeline</text></svg>
      """
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/pipeline.svg"}
      """
    And the assistant replies "It is a diagram of the deploy pipeline."
    When I ask caretz "What does the diagram show?"
    Then caretz finishes successfully
    And the website "files.test" was visited
    And the tool result for "fetch" in request 2 contains "<text>Deploy pipeline</text>"

  # Test: TestWebFetchSaysWhenAPageIsIncomplete (e2e/tool_output_test.go)
  Scenario: the assistant is told when WebFetch read only the start of a page
    WebFetch reads at most 1 MiB of a page.
    Given a website "files.test" serving "text/plain; charset=utf-8" content that repeats "ordinary output row\n" 60000 times
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/log.txt"}
      """
    And the assistant replies "I saw only the start of the log."
    When I ask caretz "What does the log say?"
    Then caretz finishes successfully
    And the website "files.test" was visited
    And the tool result for "fetch" in request 2 contains "HTTP 1 MiB capture limit"

  # Test: TestWebFetchRefusesAnOversizedDownload (e2e/tool_output_test.go)
  Scenario: WebFetch refuses a file over the download limit instead of saving part of it
    Given a website "files.test" serving "application/pdf" content that repeats "%PDF-1.4 scanned page\n" 1300000 times
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/scan.pdf"}
      """
    And the assistant replies "The scan is too large to download."
    When I ask caretz "What does the scan say?"
    Then caretz finishes successfully
    And the website "files.test" was visited
    And the tool result for "fetch" in request 2 contains "larger than the 25 MiB download limit"

  # Test: TestCancelledCommandKeepsItsLongOutput (e2e/tool_output_test.go)
  Scenario: after I cancel a command, the assistant can still read the long output it had printed
    $SAVED_REPORT is the path of the saved output.
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'; touch printed; sleep 100
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":2001,"limit":1}
      """
    And the assistant replies "The middle of the report has the needle."
    When I ask caretz "Make the report." from my editor, cancel once "printed" exists, and then ask "What was in the middle?"
    Then the tool result for "report" in request 2 contains "Full output: "
    And the tool result for "report" in request 2 contains "Command interrupted"
    And the tool result for "report" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "needle only in the middle"

  # Test: TestIncognitoLargeToolResultWritesNothing (e2e/tool_output_test.go)
  Scenario: incognito shows a preview without saving tool output
    Given the assistant runs:
      """
      awk 'BEGIN { for (i=1; i<=4001; i++) if (i==2001) print "needle only in the middle"; else print "ordinary output row" }'
      """
    And the assistant replies "Inspected the report."
    When I ask caretz "Inspect the report." with --incognito
    Then caretz finishes successfully
    And the file ".caretz/tool-output" does not exist
    And the tool result for "report" in request 2 contains "not saved in incognito mode"

  # Test: TestReadAdvancesPastAnOversizedLine (e2e/tool_output_test.go)
  Scenario: Read shows the start of an oversized line and continues at the next line
    Given the assistant runs:
      """
      awk 'BEGIN { printf "start:"; for (i=0; i<30000; i++) printf "x"; print ""; print "next line" }' > long.txt
      """
    And the assistant reads "long.txt"
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"long.txt","offset":2}
      """
    And the assistant replies "I read the start of the long line and the next line."
    When I ask caretz "Read the file with the oversized line."
    Then caretz finishes successfully
    And the tool result for "long" in request 3 contains "1: start:xxx"
    And the tool result for "long" in request 3 contains "Line 1 is 30006 bytes"
    And the tool result for "long" in request 3 contains "use Bash:"
    And the tool result for "long" in request 3 contains "cut -c"
    And the tool result for "long" in request 3 contains "Use offset=2 to continue."
    And the tool result for "next" in request 4 contains "2: next line"
    And the tool result for "next" in request 4 does not contain "start:xxx"

  # Test: TestRawWebFetchKeepsLinksInSavedPage (e2e/tool_output_test.go)
  Scenario: a raw WebFetch saves the page source so the assistant can find its links
    $SAVED_REPORT is the path returned by WebFetch. The page is fetched directly,
    through a local proxy, even though a Tavily key is set.
    Given a website "page.test" serving:
      """
      <!doctype html>
      <html><body>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <a href="/guide/install">Install guide</a>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      <p>page text</p>
      </body></html>
      """
    And a website "extract.test" serving:
      """
      {"results":[{"raw_content":"Install guide"}]}
      """
    And my shell has HTTP_PROXY set to "http://page.test"
    And my shell has CARETZ_E2E_TAVILY_EXTRACT_URL set to "http://extract.test/extract"
    And my shell has TAVILY_API_KEY set to "fake-tavily-key"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/docs","format":"raw","max_bytes":512}
      """
    And the assistant uses the "Grep" tool with:
      """
      {"pattern":"href=","path":"$SAVED_REPORT"}
      """
    And the assistant replies "The install guide is at /guide/install."
    When I ask caretz "Find the link to the install guide."
    Then caretz finishes successfully
    And the website "page.test" was visited
    And the website "extract.test" was not visited
    And the tool result for "fetch" in request 2 contains "</body></html>"
    And the tool result for "fetch" in request 2 contains "Full output: "
    And the tool result for "fetch" in request 2 does not contain "<a href=\"/guide/install\">Install guide</a>"
    And the tool result for "links" in request 3 contains "<a href=\"/guide/install\">Install guide</a>"

  # Test: TestWebFetchSavesPDFForBash (e2e/tool_output_test.go)
  Scenario: WebFetch saves a PDF that the assistant reads with Bash
    $SAVED_REPORT is the path returned by WebFetch.
    Given a website "files.test" serving:
      """
      %PDF-1.4
      (Quarterly revenue grew)
      %%EOF
      """
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/report"}
      """
    And the assistant runs:
      """
      grep -a revenue "$SAVED_REPORT"
      """
    And the assistant replies "Revenue grew."
    When I ask caretz "What does the PDF report say?"
    Then caretz finishes successfully
    And the website "files.test" was visited
    And the tool result for "fetch" in request 2 contains "Saved file: "
    And the tool result for "fetch" in request 2 contains "pdftotext"
    And the tool result for "fetch" in request 2 does not contain "Quarterly revenue grew"
    And the tool result for "text" in request 3 contains "Quarterly revenue grew"

  # Test: TestWebFetchSavesImageForLocalImage (e2e/tool_output_test.go)
  Scenario: WebFetch saves an image that the assistant looks at with LocalImage
    $SAVED_REPORT is the path returned by WebFetch.
    Given a website "files.test" serving:
      """
      GIF89a fake image
      """
    And a website "vision.test" serving:
      """
      {"choices":[{"message":{"content":"A diagram with three boxes"}}]}
      """
    And my caretz config is:
      """
      {"profiles":{"general":{"toolConfig":{"localImage":{"endpoint":"http://vision.test/v1/chat/completions","model":"fake-vision"}}}}}
      """
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/diagram"}
      """
    And the assistant uses the "LocalImage" tool with:
      """
      {"file_path":"$SAVED_REPORT"}
      """
    And the assistant replies "The diagram has three boxes."
    When I ask caretz "What does the diagram show?"
    Then caretz finishes successfully
    And the website "files.test" was visited
    And the website "vision.test" was visited
    And the tool result for "fetch" in request 2 contains "Use LocalImage to look at it."
    And the tool result for "look" in request 3 contains "A diagram with three boxes"

  # Test: TestIncognitoWebFetchDoesNotSaveFiles (e2e/tool_output_test.go)
  Scenario: incognito refuses to download a file
    Given a website "files.test" serving:
      """
      %PDF-1.4
      %%EOF
      """
    And my shell has HTTP_PROXY set to "http://files.test"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"http://93.184.216.34/report"}
      """
    And the assistant replies "I can't keep files in this session."
    When I ask caretz "Fetch the PDF report." with --incognito
    Then caretz finishes successfully
    And the file ".caretz/tool-output" does not exist
    And the tool result for "fetch" in request 2 contains "this session does not save files"

  # Test: TestWebFetchSavesPageBeyondRequestedPreview (e2e/tool_output_test.go)
  Scenario: WebFetch keeps the full page when the assistant requests a short preview
    $SAVED_REPORT is the path returned by WebFetch.
    Given a website "extract.test" serving:
      """
      {"results":[{"raw_content":"page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text end of paragraph\nneedle only in the middle\npage text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text page text end of paragraph"}]}
      """
    And my shell has CARETZ_E2E_TAVILY_EXTRACT_URL set to "http://extract.test/extract"
    And my shell has TAVILY_API_KEY set to "fake-tavily-key"
    And the assistant uses the "WebFetch" tool with:
      """
      {"url":"https://docs.test/report","max_bytes":512}
      """
    And the assistant uses the "Read" tool with:
      """
      {"file_path":"$SAVED_REPORT","offset":3,"limit":1}
      """
    And the assistant replies "I read the part beyond the preview."
    When I ask caretz "Fetch the report and inspect its middle."
    Then caretz finishes successfully
    And the website "extract.test" was visited
    And the tool result for "fetch" in request 2 contains "Full output: "
    And the tool result for "fetch" in request 2 matches the pattern "(?s)\\A.{1,512}\\z"
    And the tool result for "fetch" in request 2 does not contain "needle only in the middle"
    And the tool result for "page" in request 3 contains "3: needle only in the middle"
