# Full mode

Full mode is light mode plus a guided line-by-line review. Do every step in SKILL.md, with the additions and replacements below.

## Step 2: snippets from the facts script

Full mode runs the facts script twice: once without `--refs` to plan, and again in step 4 with `--refs`, once the page's cited lines are known.

`refs.json` is a JSON list of `[path, line]` (a line at head) or `[path, line, "old"]` (a line at the base, for code the PR removes). A reference into a file the PR deletes is read on the base side automatically. Snippets are keyed `"path:line"`, or `"path:line:old"` for an explicit old-side reference. Each covers **the whole unit the cited line belongs to**: the function, method or type in code (with its doc comment); the heading section in Markdown; the scenario in a `.feature` file; the `def`/`class` in Python (with its decorators). Data files and anything without a recognisable unit get ±12 lines. Each snippet has `kind` (`new` / `changed` / `removed` / `context` / `unchanged`), `side` (`new` or `old`), `title` (for example the function signature), `start`/`end` (line numbers on that side) and `rows` of `[type, old_no, new_no, text]`, which include the removed and added lines inside the unit. Units longer than 400 rows are trimmed around the cited line.

If any reference points at no line (past the end of the file, or a file that doesn't exist on that side), the script prints all of them to stderr and exits 2 without output. Fix the references and run it again.

Why whole units: a fixed window of lines cuts functions in half, and a reviewer judging a check needs the whole function: its guard clauses, error paths and return. Unit detection is heuristic: column-0 declarations down to their closing line for C-like languages (wrapped signatures included), indentation for Python, headings outside code fences for docs. That works for Go, Rust, C, JS/TS top-level functions and most config-free code. For class methods in JS/TS/Java the unit is the whole class, and the page's scrolling box handles that.

## Step 3: understand every layer

Read the code properly: expect to read most of the non-test code in the PR, and follow all the main runtime flows, not just the new one. In addition to SKILL.md's step 3:

- Group the changed files into 6–9 layers in a bottom-up reading order: intent docs → behaviour spec/tests → lowest-level new code → events/contracts → core logic → wiring → protocol/server → UI/glue → everything else. For each layer, write down:
  - what it does and how, in plain words (the stop's explanation);
  - 3–6 **checks**: the specific decisions, invariants, error paths, security boundaries or assumptions a reviewer should verify there, each with the `file:line` of the function or line involved. Good checks name the thing and say why it matters ("inbox file deleted only after the events are recorded, so a crash redelivers rather than loses"). They also call out assumptions the code relies on and gaps ("no e2e scenario covers a crash mid-turn"). When a check talks about several things ("the three new events"), give a reference for each one;
  - which tests cover it (list test names from `grep '^func Test'` or the equivalent in other languages).
- Give the framework (SKILL.md step 3.6) its own stops when it changed, and order them before the code they judge: **Behaviour spec** (scenarios), then **Guardrails** (sandbox policy, hooks, permissions and trust), then **Checks that judge the change** (code guards, REVIEW.md, lint, CI, the verify skill). Checks in these stops ask about the decision behind each line, for example "each new exception's reason holds for the function it names", "every new darwin test has a parity counterpart", "this new allow entry can't run arbitrary code", "this removed scenario is covered elsewhere" and "the Stop hook still runs the same checks". Cite the entry lines from `facts.framework`, so chips open the scenario, rule section or exception map inline.
- Widen the risk notes beyond architecture: error paths that ack or skip, TOCTOU checks, missing fsyncs, unbounded growth.
- To point at code the PR removes (a deleted check, a dropped fallback), cite the base-side line with `[path, line, "old"]`.

## Step 4: the page

Keep `STOPS` alongside `RISKS` and `API` in the page script; each check holds `r: [[path, line], ...]`, with an optional third element `"old"`. Before substituting the facts:

1. **Extract the cited lines from the page's own data, not with a regex over the source**, because references may be built from variables (for example `P + 'socket.go'`). Use node to slice the template from the `STOPS` definition to the end of `API`, evaluate it with `new Function(... + ';return {STOPS,RISKS,API}')`, and write every distinct reference from the stop checks, the risk notes and the API notes to `refs.json`.
2. Rerun the facts script with `--refs refs.json`.
3. Substitute `facts.json` into the placeholder (replace `</` with `<\/`), before pasting in highlight.js (see SKILL.md step 4).

Give your own CSS classes names that can't collide with each other (for example `r-add`/`r-del` for diff rows and `add`/`del` for +/− counts).

### Line references open the whole unit's diff on the page

This replaces light mode's links. Don't rely on GitHub anchors to show a cited line. On large PRs GitHub loads the diff page progressively and collapses big files, so `#diff-<hash>R<line>` often lands a few files early or on a collapsed file. Instead, every `file:line` reference (in checks and notes) is a `<button class="ref <kind>">` chip, `file.go:48` in monospace plus a small label, that toggles an inline diff panel below the check, built from the snippet for that reference (`facts.snippets["path:line"]`, or `"path:line:old"` for an old-side reference):

- Chip label and left-border colour come from the snippet's `kind`: **new file** (green), **changed** (amber), **removed** (red), **next to a change** (blue), **unchanged** (grey).
- **Panel header:** the unit's `title` (for example the function signature) in semibold monospace; below it, the path, "lines start–end" (say "base lines" when `side` is `old`) and the unit's +/− counts. Then, if the unit is long, an "Expand all N lines" toggle, and two links:
  - **Open in PR**, only when the file's `diff_url` is set: `diff_url + 'R' + line` for a new-side line the diff shows, `diff_url + 'L' + line` for an old-side line, otherwise plain `diff_url`;
  - **Full file**, only when `facts.repo_url` is set: `<repo_url>/blob/<head_full>/<path>#L<line>`, or `<base_full>` in place of `<head_full>` for an old-side line, with `white-space: nowrap`.

  Without either (a local branch with no GitHub remote), the panel is the only view, which is fine.
- **Panel body:** one row per line, with old number, new number, a `+`/`−` marker and the code (`white-space: pre`, `tab-size: 4`, horizontally scrollable). Added rows have a green tint, removed rows a red tint with muted text, and the cited row an amber tint with an amber inset left bar. All tints use `light-dark()`. Find the cited row by its new number, or by its old number when `side` is `old`.
- **Length:** show the whole unit. If it has more than about 24 rows, cap the body at `max-height: 26em` with its own scroll. On opening, scroll the box (not the page) so the cited row sits a third of the way down (`box.scrollTop = hit.offsetTop - box.clientHeight/3`, with the box `position: relative`). The expand toggle removes the cap.
- Use delegated click handlers. Set `aria-expanded` on the chip and the toggle, and use `CSS.escape` when looking up the open panel.
- Put a one-line legend for the chip colours above the stops. Tell the reader in the stops' context block that clicking a reference opens the whole function (or doc section, or scenario) right there, scrolled to the cited line.

### Sections, in order (full)

1. **Header.** As in light mode, plus a muted "How to use this page" line.
2. **Review route (the hero picture).** A metro-style SVG line with one station per stop, labelled with a short name and its number of checks. Clicking a station scrolls to its stop, and stations fill in when all their checks are ticked. Draw it at real pixel size with a ResizeObserver, horizontal zig-zag on wide screens and a vertical list under 600px. Show "N of M checks done".
3. **Where the change lives.** As in light mode.
4. **How using it changes (API before and after).** As in light mode, with reference chips in the "Worth checking" notes.
5. **The framework: what runs and judges this change.** As in light mode, with reference chips in the cards. Each pipeline box links to the stop that reviews it.
6. **How the pieces connect.** As in light mode.
7. **The main flow.** As in light mode.
8. **Lifecycle / state** (only if there is one). As in light mode.
9. **Review stops.** This is the core of the page. Start with a context block, then the chip legend. Each stop is an `<article>` with:
   - a numbered dot in the stop's line colour, and the stop name;
   - an **explanation paragraph** (3–5 sentences): what this layer does, how it works, and what kind of review it needs (for example, "plain systems code" or "partly a security review, because definitions can come from a cloned repo");
   - **"What to check"**: the checks as a list. Each check has a checkbox (ticks are stored in localStorage keyed by `(pr_url || repo_url || 'local')` + `head_full`, wrapped in try/catch), the check text, its reference chips, and an empty container for snippet panels;
   - **"Tests that cover this"**: one short line naming what the tests exercise;
   - a collapsed `<details>` labelled "Show the N files in this stop · +a −d", containing the file list with diff links (when `diff_url` is set) and added/deleted/test tags. Files are reference material, not the review unit, so there are no per-file checkboxes.

   Assign files to stops with regexes in order, first match wins, ending in a catch-all `/./`. Include a "Clear all ticks" button.
10. **Worth a closer look.** As in light mode, with reference chips and their own snippet container.
11. **Commits.** Context block (whether reading commit by commit is worthwhile), then a table of sha, subject, files and +/−. When `merges_skipped` is not 0, add a muted line saying how many merge commits were left out.

## Step 5: extra checks

- Confirm `facts.snippets` has an entry for every distinct reference (its count must equal the length of `refs.json`). Print each snippet's row count, line range and title in one table and scan it. Every code reference should show a sensible unit (a function signature, a type, a section heading or a scenario), and none should be an accidental ±12 fallback in a code file (an empty `title` in a code file means the fallback was used). Repoint any `unchanged` reference to the changed line it is really about, unless it is deliberately about existing code.
- **Test the click.** Make a throwaway copy of the page with a script appended that clicks two chips (one short unit in a new file, one long unit in a modified file) and records each panel's position on `document.body.dataset`. Get the positions with `--dump-dom`, screenshot with `--virtual-time-budget=2000`, and crop around each position. Check that the short unit shows whole, top to closing brace; that the long one opens scrolled to the highlighted line with the expand toggle in the header; that the code is in normal text colour; and that removed and added lines show correctly.
- Confirm every file in `facts.files` lands in exactly one stop.
- When rereading as a newcomer, also check that each stop's explanation says what the layer does before its checks.
