---
name: pr-visual-review
description: "Turn a pull request or branch diff into a visual HTML page. By default a light overview: architecture (package diagram, main flow), API, CLI and config changes before and after, and the risks worth asking about. Say 'full' for the detailed review: explained review stops with checks that open the whole changed function inline, a review route and the commit list."
---

# PR visual review

Use this when the user wants to understand or review a PR or branch and raw diffs are not enough. The deliverable is one self-contained HTML page, published as an artifact. Write it for a reader who has never seen this codebase. The page explains the change and directs attention; it is not a file listing.

## Pick the mode

- **Light (the default).** The higher-level view: what the change does, how the architecture changes, how using the software changes (API, CLI, config, formats), and the few risks worth asking about. No review stops, no per-layer checks, no inline diffs, no file categorisation. Use it unless the user asks for more.
- **Full.** Everything in light, plus a guided line-by-line review: the change split into 6–9 explained stops, each with checks whose references open the whole changed function inline, a review route with ticks, and the commit list. Use it when the user says "full", "detailed", "deep", "line by line", "with diffs", or asks for review stops or checks. Then read [references/full.md](references/full.md) before step 3 and follow it where it adds to or replaces a step below.

If the request is ambiguous, use light, and end the reply with one line saying a full review is available.

## 1. Get the code

- GitHub PR URL: clone the repo (shallow is fine) into the scratchpad, then `git fetch --depth=500 origin pull/<n>/head:pr<n>` and fetch the base branch. Find the base with `git merge-base <base> pr<n>`.
- Local branch: use it directly against its base (`main` unless told otherwise). Pass `--pr-url` too if the branch has an open PR (`gh pr view --json url -q .url`).
- Private repo: clone with `gh repo clone`, which uses the user's existing GitHub login.

## 2. The facts script

The script is `scripts/pr_facts.py` in this skill's directory. Run it from there, always with `python3 -I`, so nothing in the reviewed repo can be imported. Light mode runs it once, without `--refs`; full mode runs it again with `--refs` (see the reference).

```text
python3 -I <skill_dir>/scripts/pr_facts.py <repo_dir> <base_ref> <head_ref> [--pr-url https://github.com/<owner>/<repo>/pull/<n>] [--refs refs.json] > facts.json
```

It outputs:
- totals and a per-directory breakdown by kind (code/test/docs/config);
- each file with its status (added/deleted/modified), `diff_url` (the PR's diff anchor for that file, `<pr>/files#diff-<sha256(path)>`; empty without `--pr-url`), `changed` (new-side line ranges added or edited) and `shown` (ranges the PR diff displays: the edits plus 3 lines of context);
- the commit list with sizes (merge commits left out; `merges_skipped` counts them), `base_full` and `head_full` (full SHAs), and `repo_url` (`https://github.com/<owner>/<repo>`, from `--pr-url` or else the `origin` remote; empty when neither is on GitHub, `--repo-url` overrides it);
- with `--refs refs.json`: `snippets`, the whole function, section or scenario around each cited line. Full mode only; the reference describes it.

The script's tests: `python3 -I <skill_dir>/scripts/test_pr_facts.py`. Run them after changing the script.

## 3. Understand the change before writing anything

The page is only as good as your understanding. Light mode needs the shape of the change, not every function: read the intent, the new packages and the public surfaces properly, and skim the rest.

1. Read any plan, design doc, ADR or README added in the PR, plus the PR description if available. Note what the feature is, what was different before, and the decisions the code must live up to.
2. Work out which packages or modules are new: compare `git ls-tree` at the base with the head. Map internal imports between the changed packages, and note which existing packages now depend on new ones.
3. Follow the main runtime flow that the change adds or alters, end to end. Note the problem the mechanism solves. Find any state or lifecycle it introduces (statuses, events, recovery or retry logic) and what failure it guards against.
4. List every term, participant and helper function you will put in a diagram, with what it is in the code. These become the glossaries.
5. **Map every public surface the PR changes**, so the page can show how using the software evolves. Go through each surface that applies: the CLI (commands, flags, slash commands, and changed meanings of existing flags); config files; user-authored definition files (agents, plugins, manifests); the tools or prompts the model sees; wire protocols (HTTP, RPC, ACP and the like: new methods, notifications, fields, and changed ordering or timing); the library API (exported names added, removed, renamed or changed, found with `git diff <base> <head> -- <public package dirs> | grep '^[+-]func\|^[+-]type\|^[+-]var\|^[+-]const'`); and on-disk formats (logs, state dirs). For each surface, write:
   - a one-line summary of what is new (for the overview table) and a 2–3 sentence summary of how usage changes;
   - a realistic **before** example (how someone used it at the base commit, taken from the base docs or code: `git show <base>:<path>`) and an **after** example (how they use it now, taken from the PR's docs and code). Use the real syntax: commands, config JSON, frontmatter, tool calls, protocol messages, Go calls. Comment the new lines in the after example so the difference stands out;
   - a compatibility verdict: **Additive** (only new things), **Additive, behaviour change** (something that existed now behaves differently; name it), or **Breaking** (something was removed or renamed, or now fails). Check removals and changed meanings explicitly, not just additions;
   - 1–3 "worth checking" notes with `file:line`: behaviour changes users will notice, accidental API surface (for example an exported alias of an internal struct, which makes every field public), trust or security implications of new fields, and docs that should mention the change.

   Verify every before/after example against the code or docs (flag names, field names, function signatures). Don't invent an API.
6. Note 3–6 things worth asking about at this level, each with `file:line`: new dependencies between packages, layering that goes the wrong way, permission or security changes, trust in new config or definition fields, prompt-injection surfaces, compatibility breaks, on-disk format changes without migration, unrelated changes bundled in (config, CI, permission allowlists). Phrase these as questions unless you have proven the bug.

**Cite lines the PR changed.** In a modified file, cite a line inside its `changed` ranges (the new function, field or branch), not an unchanged line elsewhere in the file. Cite an unchanged line only when the point is precisely about existing code the change relies on.

## 4. Build the page

Publish one self-contained HTML file as an artifact (read the artifact guide's `pages`, `design` and `diagrams` topics first in the session). Write it as a template with a `__FACTS__` placeholder inside `<script type="application/json" id="facts">`. Keep the authored data (`RISKS` and `API`, where each note holds `r: [[path, line], ...]`) as plain arrays in the page script. Generate the `API` array with a small Python script and `json.dumps`, so the multi-line before/after code strings are escaped correctly. Substitute the facts into the placeholder (replace `</` with `<\/`), embedding only what the page uses: totals, the directory breakdown, the commit count, and `path`, `diff_url` and `shown` for the files the page cites. The full `facts.json` is several times larger, and the page is stored in the repo (step 6). If you ever inline a library, fill every placeholder before pasting it in: highlight.js, for one, contains `__DATA__` in its Perl grammar, and a later replace corrupts it.

Render data-driven parts with escaped strings. Authored text (explanations, notes) can contain simple trusted markup like `<code>`.

**References are links in light mode.** Render each `[path, line]` as a monospace `path:line` link: `diff_url + 'R' + line` when the file's `diff_url` is set and the line is inside its `shown` ranges, otherwise `<repo_url>/blob/<head_full>/<path>#L<line>` when `facts.repo_url` is set, otherwise plain monospace text. Open links in a new tab. (Full mode replaces these with chips that open the code inline.)

### Context before every picture

Never drop the reader into a diagram cold. Under each section heading, before the figure or list, add a short context block (`<dl class="ctx">`) with three rows of one or two sentences each:
- **What this shows:** what the picture or list is, in plain words.
- **Why it matters:** what the reader learns from it for the review.
- **How to read it:** the visual encoding: arrows, colours, dashed lines, and the direction of time.

For flow and lifecycle diagrams, start instead with one or two sentences of background that set up the problem the mechanism solves. Follow that with a glossary (`<dl class="ctx terms">`) defining every lane, participant or state name and what it is in the code. Then add a line on why the ordering or recovery matters and how to read the figure. Explain any helper function (for example, what `reconcile()` is and when it runs) before the figure relies on it.

CSS for these blocks: a two-column grid (`minmax(0,10em) minmax(0,1fr)`) with labels in muted semibold 14px, collapsing to one column under 600px.

### Sections, in order (light)

1. **Header.** The title states the finding ("X: one new subsystem, half the diff is tests"). Then a short paragraph that explains the feature to a newcomer (what it is, and what was different before). Add key figures: files, +/− lines, code lines added, test lines added, commits.
2. **Where the change lives.** Context block, then HTML stacked bar rows per directory (code/test/docs/config), showing the top ~14 and grouping the rest into "N other dirs".
3. **How using it changes (API before and after).** The most user-facing view of the PR. Start with a context block, then an overview table (surface, the one-line summary of what is new, a compatibility tag), with each surface linking to its card. Then one card per surface: a heading, a compatibility tag (green = additive, amber = behaviour change, red = breaking), the usage summary, then **Before this PR** and **After this PR** side by side as two `<pre>` blocks (grey top border for before, green for after, stacking below about 760px), then "Worth checking" notes with their references. Keep `white-space: nowrap` on `<code>` inside the table so flags don't break at hyphens. When the PR changes no public surface, replace the section with one sentence saying so.

   **Syntax highlighting for the before/after blocks.** Give each API entry a `lang: [before, after]` pair (`bash` for CLI and protocol traces, `yaml` for frontmatter, `json` for config, `go`/`python`/`typescript` for library code), and render each block as `<pre><code class="language-X">`.
   - **highlight.js for real languages.** Load highlight.js 11.9.0 from cdnjs with `<script src="https://cdnjs.cloudflare.com/ajax/libs/highlight.js/11.9.0/highlight.min.js"></script>` before the page script (the common build; it includes bash, json, yaml, go, python, typescript, rust and more). Artifacts and the project's docs site both allow cdnjs, and loading it keeps the stored page about 120 KB smaller than inlining. After rendering the cards, call `hljs.highlightElement` on every non-shell block, inside try/catch and only if `window.hljs` exists, so the text stays readable offline or if the CDN fails.
   - **A small custom highlighter for shell blocks**, because highlight.js colours only comments in shell examples, and commands and flags are the point of a CLI card. Per line: a leading `#` is a comment; otherwise the first word is the command (bold, ink colour); `-x`/`--flag` tokens are flags; quoted text is a string; `->`/`<-` are muted arrows; a trailing ` # ...` is a comment. Indented lines continue the line above, so they get no command colouring. Escape every token.
   - **Theme.** Write the token colours yourself (the stylesheet can't load from a CDN), using the page palette with `light-dark()` so both themes work: comments muted italic; keywords and types blue; strings green; numbers, literals and built-ins red; keys, attributes and flags dark amber (`light-dark(#8a5a00,#ffcf4d)`); titles in ink semibold. Reset `code` inside the blocks to `font: inherit; background: none; padding: 0`.
4. **How the pieces connect.** Context block, then a hand-drawn inline SVG package diagram. Highlight new packages in a single accent colour, label the arrows, and show non-code resources (disk, queues, sockets) as dashed boxes.
5. **The main flow.** Only when the change adds or alters a runtime mechanism. Background, glossary and why/how lines, then an SVG sequence diagram with one lane per participant and labelled arrows, with the reply path in the accent colour. Use at most two flows.
6. **Lifecycle / state** (only if there is one). Context block, then an SVG state diagram: solid arrows for the normal path, dashed accent arrows for recovery, each labelled with its rule.
7. **Worth a closer look.** Context block, then the risk notes from step 3. Each note has a severity line (Medium / Check / Minor / Known), a title that states the issue, a short paragraph ending in the question to ask the author, and its references.

Design: tech subjects have no look of their own, so use the metro palette (white or night `#0e1116`; red `#e6261f`, blue `#0a5cff`, amber `#ffb400`, green `#00a05a`) with Figtree. Use one accent (red) for "new" in diagrams and for "reply/recovery". Headers, titles, key figures and paragraphs stay plain ink on the page background: no accent-coloured header band, and no accent-coloured headings, numbers or body text. The accent is only for small marks that carry meaning (new packages and replies in diagrams, Breaking and Medium tags). SVG strokes and text use `currentColor` so dark mode works. Add a sticky row of section links above 900px. Style `<summary>` with its own disclosure triangle, at least 44px high.

## 5. Check before handing over

Find headless Chrome first and use that path as `$CHROME` below: on macOS `/Applications/Google Chrome.app/Contents/MacOS/Google Chrome` (or Chromium's `/Applications/Chromium.app/Contents/MacOS/Chromium`); on Linux the first of `google-chrome`, `chromium`, `chromium-browser` on PATH. If none exists, say the visual checks were skipped; don't claim them.

- Render the page headless at 1280px and 390px (`"$CHROME" --headless=new --screenshot`), look at the screenshots, and fix overlapping labels, clipped text and arrows crossing labels. Headless Chrome won't make a viewport narrower than 500px, so `--window-size=390,...` silently renders at 500 and crops. For the phone view, load the page in a test wrapper, `<iframe src="index.html" style="width:390px;height:6400px;border:0">`, screenshot the wrapper at 500px wide, and crop to 390. Also check for sideways overflow: in a test copy, list elements outside `pre` and `.scroll` whose right edge passes `innerWidth`, and confirm `document.documentElement.scrollWidth` doesn't exceed it. Long unbreakable text, such as nowrap file references, is the usual cause.
- **Check the accent stays off text.** In a test copy, compare the computed `color` and `background-color` of every heading, `.figs` number and paragraph with the accent colour, and list any that match. The list must be empty.
- Syntax-check the page script (for example `node -e` with `new Function(...)`) before publishing. When the page has more than one inline script, make sure you slice the right one.
- **Check the browser console**, since a syntax check doesn't catch runtime errors (for example a `//` comment that swallows the rest of a line): `"$CHROME" --headless=new --enable-logging=stderr --v=0 --dump-dom file://... 2>&1 >/dev/null | grep CONSOLE` must print nothing. Run it again after every edit to the script, because screenshots taken before an edit prove nothing about it.
- Screenshot the API section at 1280px and 390px. Check that before and after line up side by side on desktop and stack on a phone, that the overview table's "what changes" column describes what is new (not the old behaviour), and that every compatibility tag matches its card. Then check the highlighting in both themes. Test dark mode by setting `data-theme="dark"` on `<html>` in a test copy, not with Chrome's `--force-dark-mode`, which repaints the page and hides the real colours. Count the highlight spans (`.hljs-comment`, `.sh-cmd`) via `--dump-dom` to confirm highlighting ran; highlight.js comes from cdnjs, so this needs network. A count of 0 for `.sh-cmd` means the page script failed; 0 only for `.hljs-*` means the CDN didn't load.
- Check that every reference points at a line in its file's `changed` ranges, or is deliberately about existing code.
- Reread each section as a newcomer would: is every term in a figure defined above it?

## 6. Store it in the project

Reviews are kept in the repo as a record of how the architecture evolves. Write the same page to `site/static/reviews/pr-<n>.html` (for a branch without a PR, `site/static/reviews/<branch>.html`) with the file Write tool, not a shell copy. For a repo other than caretz, ask where reviews belong. Leave out the `claude:search` meta tag, which only artifacts use.

- After merge, the Pages workflow deploys `site/**`, so the review is served at `https://caretz.dev/reviews/pr-<n>.html`.
- Before merge, GitHub shows HTML files only as source. Once the branch is pushed, the page renders at `https://raw.githack.com/<owner>/<repo>/<branch>/site/static/reviews/pr-<n>.html` (a third-party service that works for public repos). Offer to add that link to the PR description, and ask before running `gh pr edit`.
- A review describes the PR at the head it was built from; its file links are pinned to that SHA. Rebuild and overwrite it when the PR changes enough to matter.
- Don't commit it without approval, as with any change.

## 7. Reply

In one or two lines, say what the page covers and point to the one or two items in "Worth a closer look" that matter most. Name the stored file. Don't repeat the page's content. In light mode, add one line saying a full review (review stops, checks, inline diffs) is available.
