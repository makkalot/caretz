---
name: pr-visual-review
description: Explain a caretz branch or pull request in a standalone visual HTML review, with an optional full walkthrough.
---

Read `.claude/skills/pr-visual-review/SKILL.md` and follow its body for light or full mode. Resolve its scripts and `references/full.md` from that skill's directory. Use this client's file-editing tools. Use the repository HTML file in step 6 as the deliverable and link it in the final reply. Run the shared browser and script checks when available. External publishing and PR edits require explicit user approval.

Bound every headless Chrome invocation, including screenshots and DOM
dumps, with `timeout -k 5s 30s` (or `gtimeout` on macOS). If neither
is installed, skip the Chrome checks. Report a timeout as an incomplete
check even if a downstream filter prints nothing, and finish the HTML review.
