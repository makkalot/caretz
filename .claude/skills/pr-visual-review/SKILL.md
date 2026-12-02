---
name: pr-visual-review
description: "Turn a pull request or branch diff into a guided, visual HTML review page: change map, before/after API changes, package diagram, flow/sequence and state diagrams, explained review stops with checks that open the whole changed function inline, and risk notes."
---

# PR visual review

Use this when the user wants to understand or review a PR or branch and raw diffs are not enough. The deliverable is one self-contained HTML page, published as an artifact, that a reviewer can work through top to bottom. Write it for a reader who has never seen this codebase. The page explains the change and directs attention; it is not a file listing.

## 1. Get the code

- GitHub PR URL: clone the repo (shallow is fine), then `git fetch --depth=500 origin pull/<n>/head:pr<n>` and fetch the base branch. Find the base with `git merge-base <base> pr<n>`.
- Local branch: use it directly against its base (`main` unless told otherwise).
- Private repo: attach it for read access first; never pre-check with curl.

## 2. The facts script

Save the script below to a scratch tools folder (not inside the repo) and always run it with `python3 -I`. You run it twice: once now without `--refs`, to plan, and again in step 4 with `--refs`, once the page's cited lines are known.

```
python3 -I pr_facts.py <repo_dir> <base_ref> <head_ref> --pr-url https://github.com/<owner>/<repo>/pull/<n> [--refs refs.json] > facts.json
```

It outputs:
- totals and a per-directory breakdown by kind (code/test/docs/config);
- each file with its status (added/deleted/modified), `diff_url` (the PR's diff anchor for that file, `<pr>/files#diff-<sha256(path)>`), `changed` (new-side line ranges added or edited) and `shown` (ranges the PR diff displays: the edits plus 3 lines of context);
- the commit list with sizes, and `head_full` (the full head SHA);
- with `--refs refs.json` (a JSON list of `[path, line]`): `snippets`, keyed `"path:line"`. Each covers **the whole unit the cited line belongs to**: the function, method or type in code (with its doc comment); the heading section in Markdown; the scenario in a `.feature` file; the `def`/`class` in Python. Data files and anything without a recognisable unit get ±12 lines. Each snippet has `kind` (`new` / `changed` / `context` / `unchanged`), `title` (for example the function signature), `start`/`end` (new-side line numbers) and `rows` of `[type, old_no, new_no, text]`, which include the removed lines inside the unit. Units longer than 400 rows are trimmed around the cited line.

Why whole units: a fixed window of lines cuts functions in half, and a reviewer judging a check needs the whole function: its guard clauses, error paths and return. Unit detection is heuristic (column-0 declarations down to their closing brace for C-like languages, indentation for Python, headings for docs). That works for Go, Rust, C, JS/TS top-level functions and most config-free code. For class methods in JS/TS/Java the unit is the whole class, and the page's scrolling box handles that.

```python
#!/usr/bin/env python3
"""Collect the facts for a guided PR review page as JSON.

Usage: pr_facts.py <repo_dir> <base_ref> <head_ref> [--pr-url URL] [--refs refs.json] > facts.json

--refs takes a JSON list of [path, line] pairs (the lines the page cites). For each,
the output gets a diff snippet around that line under "snippets", keyed "path:line".
"""
import hashlib, json, re, subprocess, sys
from collections import defaultdict
from pathlib import PurePosixPath


def git(repo, *args):
    return subprocess.run(["git", "-C", repo, *args], check=True,
                          capture_output=True, text=True).stdout


def kind(path):
    p = path.lower()
    if re.search(r"(_test\.go|\.test\.[jt]sx?|\.spec\.[jt]sx?|_test\.py|test_[^/]*\.py)$", p) \
            or re.search(r"(^|/)(e2e|tests?|__tests__|testdata|fixtures)/", p) or p.endswith(".feature"):
        return "test"
    if p.endswith((".md", ".rst", ".txt", ".adoc")) or p.startswith(("docs/", "plans/")):
        return "docs"
    if p.endswith((".json", ".yaml", ".yml", ".toml", ".lock", ".sum", ".mod")) or "/." in "/" + p:
        return "config"
    return "code"


HUNK = re.compile(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@", re.M)


def ranges(repo, mb, head, path, context):
    """New-side line ranges [start, end] of the diff hunks for one file."""
    out = git(repo, "diff", f"-U{context}", "--no-renames", mb, head, "--", path)
    spans = []
    for start, count in HUNK.findall(out):
        start, count = int(start), int(count or 1)
        if count:
            spans.append([start, start + count - 1])
    return spans


def file_rows(repo, mb, head, path):
    """Every line of the file at head as [type, old, new, text], with removed lines interleaved."""
    out = git(repo, "diff", "-U1000000", "--no-renames", mb, head, "--", path)
    rows, old, new, seen = [], 0, 0, False
    for raw in out.splitlines():
        m = HUNK.match(raw)
        if m:
            old, new, seen = int(re.match(r"^@@ -(\d+)", raw).group(1)), int(m.group(1)), True
            continue
        if not seen or raw.startswith("\\"):
            continue
        t, text = raw[:1], raw[1:]
        if t == "+":
            rows.append(["+", None, new, text]); new += 1
        elif t == "-":
            rows.append(["-", old, None, text]); old += 1
        elif t == " ":
            rows.append([" ", old, new, text]); old += 1; new += 1
    if not seen:  # file not changed by the PR
        lines = git(repo, "show", f"{head}:{path}").splitlines()
        rows = [[" ", n, n, t] for n, t in enumerate(lines, 1)]
    return rows


def indent(text):
    return len(text) - len(text.lstrip(" \t")) if text.strip() else None


COMMENT = re.compile(r"^\s*(//|#|/\*|\*|--|;)")


def unit_bounds(path, lines, line):
    """1-based [start, end] of the unit around `line` in `lines` (new-side text), and its title.

    Markdown: the heading section. Gherkin: the Scenario. Python: the def/class by indentation.
    Other code: the top-level declaration (a line at column 0 down to its closing line at column 0).
    Falls back to a window of +-12 lines when no unit is found.
    """
    n, i = len(lines), line - 1
    low = path.lower()
    if low.endswith((".md", ".markdown")):
        heads = [k for k in range(n) if re.match(r"^#{1,6} ", lines[k])]
        s = max([k for k in heads if k <= i], default=None)
        if s is not None:
            level = len(lines[s]) - len(lines[s].lstrip("#"))
            e = next((k for k in heads if k > s and len(lines[k]) - len(lines[k].lstrip("#")) <= level), n) - 1
            return s + 1, e + 1, lines[s].strip()
    elif low.endswith(".feature"):
        heads = [k for k in range(n) if re.match(r"^\s*(Scenario|Scenario Outline|Background|Feature):", lines[k])]
        s = max([k for k in heads if k <= i], default=None)
        if s is not None:
            e = next((k for k in heads if k > s), n) - 1
            return s + 1, e + 1, lines[s].strip()
    elif low.endswith(".py"):
        for s in range(i, -1, -1):
            m = re.match(r"^(\s*)(async\s+def|def|class)\b", lines[s])
            if m and (indent(lines[i]) is None or len(m.group(1)) < (indent(lines[i]) or 0) or s == i):
                base = len(m.group(1))
                e = s
                for k in range(s + 1, n):
                    if lines[k].strip() and indent(lines[k]) <= base:
                        break
                    e = k
                return s + 1, e + 1, lines[s].strip().rstrip(":")
    elif not low.endswith((".json", ".yaml", ".yml", ".toml", ".txt", ".lock", ".sum", ".mod")):
        top = lambda k: lines[k][:1] not in ("", " ", "\t") and not COMMENT.match(lines[k])
        s = next((k for k in range(i, -1, -1) if top(k) and not re.match(r"^[)}\]]", lines[k])), None)
        if s is not None:
            e = s
            opens = lines[s].rstrip().endswith(("{", "(", "["))
            for k in range(s + 1, n):
                if opens and re.match(r"^[)}\]]", lines[k]):
                    e = k
                    break
                if not opens and (top(k) or not lines[k].strip()):
                    break
                e = k
            if e >= i:
                while s > 0 and COMMENT.match(lines[s - 1]):  # keep the doc comment above it
                    s -= 1
                title = next((lines[k].strip() for k in range(s, e + 1) if not COMMENT.match(lines[k])), "")
                return s + 1, e + 1, title.rstrip("{( ").strip()
    return max(1, line - 12), min(n, line + 12), ""


def snippet(repo, mb, head, path, line, max_rows=400):
    """The whole unit (function, type, doc section, scenario) around a new-side line.

    Returns {"kind", "title", "start", "end", "rows": [[type, old, new, text]]}, rows including the
    removed lines that fall inside the unit. kind is "new", "changed", "context" or "unchanged".
    """
    rows = file_rows(repo, mb, head, path)
    lines = [r[3] for r in rows if r[2] is not None]
    start, end, title = unit_bounds(path, lines, line)
    idx = [k for k, r in enumerate(rows) if r[2] is not None and start <= r[2] <= end]
    window = rows[idx[0]:idx[-1] + 1]
    if len(window) > max_rows:  # very long unit: keep the part around the cited line
        hit = next(k for k, r in enumerate(window) if r[2] == line)
        lo = max(0, min(hit - max_rows // 3, len(window) - max_rows))
        window = window[lo:lo + max_rows]
    hit_row = next(r for r in rows if r[2] == line)
    all_new = all(r[0] == "+" for r in rows)
    changed = any(r[0] != " " for r in rows)
    kind = "new" if all_new else "changed" if hit_row[0] == "+" else "context" if changed and any(
        r[0] != " " for r in window) else "unchanged"
    return {"kind": kind, "title": title, "start": start, "end": end, "rows": window}


def main():
    repo, base, head = sys.argv[1:4]
    pr_url = sys.argv[sys.argv.index("--pr-url") + 1] if "--pr-url" in sys.argv else ""
    mb = git(repo, "merge-base", base, head).strip()
    status = dict(reversed(l.split("\t")[:2]) for l in git(repo, "diff", "--name-status", "--no-renames", mb, head).splitlines())
    files = []
    for line in git(repo, "diff", "--numstat", "--no-renames", mb, head).splitlines():
        a, d, path = line.split("\t")
        a, d = (0, 0) if a == "-" else (int(a), int(d))
        parent = str(PurePosixPath(path).parent)
        files.append({
            "path": path, "add": a, "del": d, "kind": kind(path),
            "status": {"A": "added", "D": "deleted"}.get(status.get(path, "M"), "modified"),
            "dir": "." if parent == "." else parent,
            "diff_url": f"{pr_url}/files#diff-{hashlib.sha256(path.encode()).hexdigest()}" if pr_url else "",
            # lines added or edited, and lines the PR diff shows (edits plus 3 lines of context)
            "changed": ranges(repo, mb, head, path, 0) if a else [],
            "shown": ranges(repo, mb, head, path, 3) if a else [],
        })
    dirs = defaultdict(lambda: {"code": 0, "test": 0, "docs": 0, "config": 0, "files": 0})
    for f in files:
        dirs[f["dir"]][f["kind"]] += f["add"] + f["del"]
        dirs[f["dir"]]["files"] += 1
    commits = []
    for c in git(repo, "rev-list", "--reverse", f"{mb}..{head}").split():
        subject = git(repo, "log", "-1", "--format=%s", c).strip()
        a = d = n = 0
        for l in git(repo, "show", "--numstat", "--format=", c).splitlines():
            x, y, _ = l.split("\t")
            n += 1
            if x != "-":
                a, d = a + int(x), d + int(y)
        commits.append({"sha": c[:7], "subject": subject, "add": a, "del": d, "files": n})
    snippets = {}
    if "--refs" in sys.argv:
        for path, line in json.load(open(sys.argv[sys.argv.index("--refs") + 1])):
            snippets[f"{path}:{line}"] = snippet(repo, mb, head, path, int(line))
    totals = defaultdict(int)
    for f in files:
        totals[f["kind"]] += f["add"]
    print(json.dumps({
        "base": mb[:7], "head": git(repo, "rev-parse", "--short", head).strip(),
        "head_full": git(repo, "rev-parse", head).strip(), "pr_url": pr_url,
        "totals": {"files": len(files), "add": sum(f["add"] for f in files),
                   "del": sum(f["del"] for f in files), "added_by_kind": totals},
        "dirs": [{"dir": k, **v} for k, v in sorted(dirs.items(), key=lambda kv: -sum(v for k2, v in kv[1].items() if k2 != "files"))],
        "files": sorted(files, key=lambda f: -(f["add"] + f["del"])),
        "commits": commits,
        "snippets": snippets,
    }, indent=1))


if __name__ == "__main__":
    main()
```

## 3. Understand the change before writing anything

The page is only as good as your understanding, so read the code properly. Expect to read most of the non-test code in the PR.

1. Read any plan, design doc, ADR or README added in the PR, plus the PR description if available. Note what the feature is, what was different before, and the decisions the code must live up to.
2. Work out which packages or modules are new: compare `git ls-tree` at the base with the head. Map internal imports between the changed packages.
3. Follow the main runtime flows end to end. Note the problem each mechanism solves.
4. Find any state or lifecycle (statuses, events, recovery or retry logic) and what failure it guards against.
5. Group the changed files into 6–9 layers in a bottom-up reading order: intent docs → behaviour spec/tests → lowest-level new code → events/contracts → core logic → wiring → protocol/server → UI/glue → everything else. For each layer, write down:
   - what it does and how, in plain words (the stop's explanation);
   - 3–6 **checks**: the specific decisions, invariants, error paths, security boundaries or assumptions a reviewer should verify there, each with the `file:line` of the function or line involved. Good checks name the thing and say why it matters ("inbox file deleted only after the events are recorded, so a crash redelivers rather than loses"). They also call out assumptions the code relies on and gaps ("no e2e scenario covers a crash mid-turn"). When a check talks about several things ("the three new events"), give a reference for each one;
   - which tests cover it (list test names from `grep '^func Test'` or the equivalent in other languages).
6. List every term, participant and helper function you will put in a diagram, with what it is in the code. These become the glossaries.
7. Note things worth asking about, each with `file:line`: error paths that ack or skip, TOCTOU checks, missing fsyncs, unbounded growth, permission or security changes, prompt-injection surfaces, unrelated changes bundled in (config, CI, permission allowlists). Phrase these as questions unless you have proven the bug.

8. **Map every public surface the PR changes**, so the page can show how using the software evolves. Go through each surface that applies: the CLI (commands, flags, slash commands, and changed meanings of existing flags); config files; user-authored definition files (agents, plugins, manifests); the tools or prompts the model sees; wire protocols (HTTP, RPC, ACP and the like: new methods, notifications, fields, and changed ordering or timing); the library API (exported names added, removed, renamed or changed, found with `git diff <base> <head> -- <public package dirs> | grep '^[+-]func\|^[+-]type\|^[+-]var\|^[+-]const'`); and on-disk formats (logs, state dirs). For each surface, write:
   - a one-line summary of what is new (for the overview table) and a 2–3 sentence summary of how usage changes;
   - a realistic **before** example (how someone used it at the base commit, taken from the base docs or code: `git show <base>:<path>`) and an **after** example (how they use it now, taken from the PR's docs and code). Use the real syntax: commands, config JSON, frontmatter, tool calls, protocol messages, Go calls. Comment the new lines in the after example so the difference stands out;
   - a compatibility verdict: **Additive** (only new things), **Additive, behaviour change** (something that existed now behaves differently; name it), or **Breaking** (something was removed or renamed, or now fails). Check removals and changed meanings explicitly, not just additions;
   - 1–3 "worth checking" notes with `file:line`: behaviour changes users will notice, accidental API surface (for example an exported alias of an internal struct, which makes every field public), trust or security implications of new fields, and docs that should mention the change.

   Verify every before/after example against the code or docs (flag names, field names, function signatures). Don't invent an API.

**Cite lines the PR changed.** In a modified file, cite a line inside its `changed` ranges (the new function, field or branch), not an unchanged line elsewhere in the file. Cite an unchanged line only when the point is precisely about existing code the change relies on.

## 4. Build the page

Publish one self-contained HTML file as an artifact (read the artifact guide's `pages`, `design` and `diagrams` topics first in the session). Write it as a template with a `__FACTS__` placeholder inside `<script type="application/json" id="facts">`. Keep the authored data (`STOPS`, `RISKS` and `API`, where each check or note holds `r: [[path, line], ...]`) as plain arrays in the page script. Generate the `API` array with a small Python script and `json.dumps`, so the multi-line before/after code strings are escaped correctly. Then:

1. **Extract the cited lines from the page's own data, not with a regex over the source**, because references may be built from variables (for example `P + 'socket.go'`). Use node to slice the template from the `STOPS` definition to the end of `API`, evaluate it with `new Function(... + ';return {STOPS,RISKS,API}')`, and write every distinct `[path, line]` from the stop checks, the risk notes and the API notes to `refs.json`.
2. Rerun the facts script with `--refs refs.json`.
3. Substitute `facts.json` into the placeholder (replace `</` with `<\/`).

Render data-driven parts with escaped strings. Authored text (explanations, checks) can contain simple trusted markup like `<code>`. Give your own CSS classes names that can't collide with each other (for example `r-add`/`r-del` for diff rows and `add`/`del` for +/− counts).

### Context before every picture

Never drop the reader into a diagram cold. Under each section heading, before the figure or list, add a short context block (`<dl class="ctx">`) with three rows of one or two sentences each:
- **What this shows:** what the picture or list is, in plain words.
- **Why it matters:** what the reader learns from it for the review.
- **How to read it:** the visual encoding: arrows, colours, dashed lines, and the direction of time.

For flow and lifecycle diagrams, start instead with one or two sentences of background that set up the problem the mechanism solves. Follow that with a glossary (`<dl class="ctx terms">`) defining every lane, participant or state name and what it is in the code. Then add a line on why the ordering or recovery matters and how to read the figure. Explain any helper function (for example, what `reconcile()` is and when it runs) before the figure relies on it.

CSS for these blocks: a two-column grid (`minmax(0,10em) minmax(0,1fr)`) with labels in muted semibold 14px, collapsing to one column under 600px.

### Line references open the whole unit's diff on the page

Don't rely on GitHub anchors to show a cited line. On large PRs GitHub loads the diff page progressively and collapses big files, so `#diff-<hash>R<line>` often lands a few files early or on a collapsed file. Instead, every `file:line` reference (in checks and notes) is a `<button class="ref <kind>">` chip, `file.go:48` in monospace plus a small label, that toggles an inline diff panel below the check, built from `facts.snippets["path:line"]`:

- Chip label and left-border colour come from the snippet's `kind`: **new file** (green), **changed** (amber), **next to a change** (blue), **unchanged** (grey).
- **Panel header:** the unit's `title` (for example the function signature) in semibold monospace; below it, the path, "lines start–end" and the unit's +/− counts. Then, if the unit is long, an "Expand all N lines" toggle, and two links: **Open in PR** (`diff_url + 'R' + line` when the diff shows the line, otherwise the file at head) and **Full file** (`https://github.com/<owner>/<repo>/blob/<head_full>/<path>#L<line>`, `white-space: nowrap`).
- **Panel body:** one row per line, with old number, new number, a `+`/`−` marker and the code (`white-space: pre`, `tab-size: 4`, horizontally scrollable). Added rows have a green tint, removed rows a red tint with muted text, and the cited row an amber tint with an amber inset left bar. All tints use `light-dark()`.
- **Length:** show the whole unit. If it has more than about 24 rows, cap the body at `max-height: 26em` with its own scroll. On opening, scroll the box (not the page) so the cited row sits a third of the way down (`box.scrollTop = hit.offsetTop - box.clientHeight/3`, with the box `position: relative`). The expand toggle removes the cap.
- Use delegated click handlers. Set `aria-expanded` on the chip and the toggle, and use `CSS.escape` when looking up the open panel.
- Put a one-line legend for the four chip colours above the stops. Tell the reader in the stops' context block that clicking a reference opens the whole function (or doc section, or scenario) right there, scrolled to the cited line.

### Sections, in order

1. **Header.** The title states the finding ("X: one new subsystem, half the diff is tests"). Then a short paragraph that explains the feature to a newcomer (what it is, and what was different before), and a muted "How to use this page" line. Add key figures: files, +/− lines, code lines added, test lines added, commits.
2. **Review route (the hero picture).** A metro-style SVG line with one station per stop, labelled with a short name and its number of checks. Clicking a station scrolls to its stop, and stations fill in when all their checks are ticked. Draw it at real pixel size with a ResizeObserver, horizontal zig-zag on wide screens and a vertical list under 600px. Show "N of M checks done".
3. **Where the change lives.** Context block, then HTML stacked bar rows per directory (code/test/docs/config), showing the top ~14 and grouping the rest into "N other dirs".
4. **How using it changes (API before and after).** Place this right after the change map: it is the most user-facing view of the PR and frames everything below it. Start with a context block, then an overview table (surface, the one-line summary of what is new, a compatibility tag), with each surface linking to its card. Then one card per surface: a heading, a compatibility tag (green = additive, amber = behaviour change, red = breaking), the usage summary, then **Before this PR** and **After this PR** side by side as two `<pre>` blocks (grey top border for before, green for after, stacking below about 760px), then "Worth checking" notes with reference chips that open snippets like everywhere else. Keep `white-space: nowrap` on `<code>` inside the table so flags don't break at hyphens.

   **Syntax highlighting for the before/after blocks.** Give each API entry a `lang: [before, after]` pair (`bash` for CLI and protocol traces, `yaml` for frontmatter, `json` for config, `go`/`python`/`typescript` for library code), and render each block as `<pre><code class="language-X">`.
   - **highlight.js for real languages.** Inline highlight.js 11.9.0 rather than loading it, so the page works offline and can be screenshot-tested here: `npm install @highlightjs/cdn-assets@11.9.0` in a scratch folder, then paste its `highlight.min.js` (the common build; it includes bash, json, yaml, go, python, typescript, rust and more) into a `<script>` before the page script. Check the file contains no `</script`, and don't execute it outside the browser. After rendering the cards, call `hljs.highlightElement` on every non-shell block, inside try/catch and only if `window.hljs` exists, so the text stays readable if the library is missing.
   - **A small custom highlighter for shell blocks**, because highlight.js colours only comments in shell examples, and commands and flags are the point of a CLI card. Per line: a leading `#` is a comment; otherwise the first word is the command (bold, ink colour); `-x`/`--flag` tokens are flags; quoted text is a string; `->`/`<-` are muted arrows; a trailing ` # ...` is a comment. Indented lines continue the line above, so they get no command colouring. Escape every token.
   - **Theme.** Write the token colours yourself (the stylesheet can't load from a CDN), using the page palette with `light-dark()` so both themes work: comments muted italic; keywords and types blue; strings green; numbers, literals and built-ins red; keys, attributes and flags dark amber (`light-dark(#8a5a00,#ffcf4d)`); titles in ink semibold. Reset `code` inside the blocks to `font: inherit; background: none; padding: 0`.
5. **How the pieces connect.** Context block, then a hand-drawn inline SVG package diagram. Highlight new packages in a single accent colour, label the arrows, and show non-code resources (disk, queues, sockets) as dashed boxes.
6. **The main flow.** Background, glossary and why/how lines, then an SVG sequence diagram with one lane per participant and labelled arrows, with the reply path in the accent colour. Use at most two flows.
7. **Lifecycle / state** (only if there is one). Context block, then an SVG state diagram: solid arrows for the normal path, dashed accent arrows for recovery, each labelled with its rule.
8. **Review stops.** This is the core of the page. Start with a context block, then the chip legend. Each stop is an `<article>` with:
   - a numbered dot in the stop's line colour, and the stop name;
   - an **explanation paragraph** (3–5 sentences): what this layer does, how it works, and what kind of review it needs (for example, "plain systems code" or "partly a security review, because definitions can come from a cloned repo");
   - **"What to check"**: the checks as a list. Each check has a checkbox (ticks are stored in localStorage keyed by PR URL + head SHA, wrapped in try/catch), the check text, its reference chips, and an empty container for snippet panels;
   - **"Tests that cover this"**: one short line naming what the tests exercise;
   - a collapsed `<details>` labelled "Show the N files in this stop · +a −d", containing the file list with diff links and added/deleted/test tags. Files are reference material, not the review unit, so there are no per-file checkboxes.

   Assign files to stops with regexes in order, first match wins, ending in a catch-all `/./`. Include a "Clear all ticks" button.
9. **Worth a closer look.** Context block, then risk notes. Each note has a severity line (Medium / Check / Minor / Known), a title that states the issue, a short paragraph ending in the question to ask the author, and reference chips with their own snippet container.
10. **Commits.** Context block (whether reading commit by commit is worthwhile), then a table of sha, subject, files and +/−.

Design: tech subjects have no look of their own, so use the metro palette (white or night `#0e1116`; red `#e6261f`, blue `#0a5cff`, amber `#ffb400`, green `#00a05a`) with Figtree. Use one accent (red) for "new" in diagrams and for "reply/recovery". SVG strokes and text use `currentColor` so dark mode works. Add a sticky row of section links above 900px. Style `<summary>` with its own disclosure triangle, at least 44px high.

## 5. Check before handing over

- Render the page headless at 1280px and 390px (`google-chrome --headless=new --screenshot`), look at the screenshots, and fix overlapping labels, clipped text and arrows crossing labels.
- Syntax-check the page script (for example `node -e` with `new Function(...)`) before publishing. When the page has more than one inline script, make sure you slice the right one.
- **Check the browser console**, since a syntax check doesn't catch runtime errors (for example a `//` comment that swallows the rest of a line): `google-chrome --headless=new --enable-logging=stderr --v=0 --dump-dom file://... 2>&1 >/dev/null | grep CONSOLE` must print nothing. Run it again after every edit to the script, because screenshots taken before an edit prove nothing about it.
- Confirm `facts.snippets` has an entry for every distinct reference (its count must equal the length of `refs.json`). Print each snippet's row count, line range and title in one table and scan it. Every code reference should show a sensible unit (a function signature, a type, a section heading or a scenario), and none should be an accidental ±12 fallback in a code file. Repoint any `unchanged` reference to the changed line it is really about, unless it is deliberately about existing code.
- **Test the click.** Make a throwaway copy of the page with a script appended that clicks two chips (one short unit in a new file, one long unit in a modified file) and records each panel's position on `document.body.dataset`. Get the positions with `--dump-dom`, screenshot with `--virtual-time-budget=2000`, and crop around each position. Check that the short unit shows whole, top to closing brace; that the long one opens scrolled to the highlighted line with the expand toggle in the header; that the code is in normal text colour; and that removed and added lines show correctly.
- Screenshot the API section at 1280px and 390px. Check that before and after line up side by side on desktop and stack on a phone, that the overview table's "what changes" column describes what is new (not the old behaviour), and that every compatibility tag matches its card. Then check the highlighting in both themes. Test dark mode by setting `data-theme="dark"` on `<html>` in a test copy, not with Chrome's `--force-dark-mode`, which repaints the page and hides the real colours. Count the highlight spans (`.hljs-comment`, `.sh-cmd`) via `--dump-dom` to confirm highlighting ran. A count of 0 means the script failed.
- Confirm every file in `facts.files` lands in exactly one stop.
- Reread each section as a newcomer would: is every term in a figure defined above it? Does each stop's explanation say what the layer does before its checks?

## 6. Reply

In one or two lines, say what the page covers and point to the one or two items in "Worth a closer look" that matter most. Don't repeat the page's content.