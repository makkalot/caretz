#!/usr/bin/env python3
"""Collect the facts for a guided PR review page as JSON.

Usage:
  pr_facts.py <repo_dir> <base_ref> <head_ref> [--pr-url URL] [--repo-url URL] [--refs refs.json] > facts.json

--refs takes a JSON list of references, the lines the page cites. Each is [path, line] for a
line at head, or [path, line, "old"] for a line on the base side (removed code). A reference
into a file the PR deletes is read on the base side automatically. For each reference the
output gets the whole unit around that line under "snippets", keyed "path:line" (or
"path:line:old" for an explicit old-side reference).

Run it with `python3 -I`, so nothing in the reviewed repo can be imported.
"""
import argparse
import functools
import hashlib
import json
import re
import subprocess
import sys
from collections import defaultdict
from pathlib import PurePosixPath


class RefError(Exception):
    """A reference that does not point at a line in the file."""


def git(repo, *args):
    return subprocess.run(["git", "-c", "core.quotePath=false", "-C", repo, *args],
                          check=True, capture_output=True, text=True).stdout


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


HUNK = re.compile(r"^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,(\d+))? @@", re.M)


def ranges(repo, mb, head, path, context):
    """New-side line ranges [start, end] of the diff hunks for one file."""
    out = git(repo, "diff", f"-U{context}", "--no-renames", mb, head, "--", path)
    spans = []
    for _, start, count in HUNK.findall(out):
        start, count = int(start), int(count or 1)
        if count:
            spans.append([start, start + count - 1])
    return spans


@functools.lru_cache(maxsize=None)
def file_rows(repo, mb, head, path):
    """Every line of the file as (type, old, new, text), removed lines interleaved.

    A file the PR deletes has only "-" rows; a file it does not touch only " " rows.
    """
    out = git(repo, "diff", "-U1000000", "--no-renames", mb, head, "--", path)
    rows, old, new, seen = [], 0, 0, False
    for raw in out.splitlines():
        m = HUNK.match(raw)
        if m:
            old, new, seen = int(m.group(1)), int(m.group(2)), True
            continue
        if not seen or raw.startswith("\\"):
            continue
        t, text = raw[:1], raw[1:]
        if t == "+":
            rows.append(("+", None, new, text)); new += 1
        elif t == "-":
            rows.append(("-", old, None, text)); old += 1
        elif t == " ":
            rows.append((" ", old, new, text)); old += 1; new += 1
    if not seen:  # file not changed by the PR
        lines = git(repo, "show", f"{head}:{path}").splitlines()
        rows = [(" ", n, n, t) for n, t in enumerate(lines, 1)]
    return tuple(rows)


def indent(text):
    return len(text) - len(text.lstrip(" \t")) if text.strip() else None


COMMENT = re.compile(r"^\s*(//|#|/\*|\*|--|;)")
# A line that only closes a block: "}", ")", "]", "});", "},". Not ") error {", which ends a
# wrapped Go signature and opens the body.
CLOSER = re.compile(r"^[)}\]]+[;,]?\s*$")
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})")


def markdown_headings(lines):
    """Indexes of heading lines, skipping fenced code (a "# comment" in a sh block is not a heading)."""
    heads, fence = [], None
    for k, text in enumerate(lines):
        m = FENCE.match(text)
        if m:
            if fence is None:
                fence = m.group(1)[0]
            elif m.group(1)[0] == fence:
                fence = None
            continue
        if fence is None and re.match(r"^#{1,6} ", text):
            heads.append(k)
    return heads


def unit_bounds(path, lines, line):
    """1-based [start, end] of the unit around `line` in `lines`, and its title.

    Markdown: the heading section. Gherkin: the Scenario. Python: the def/class by indentation,
    with its decorators. Other code: the top-level declaration (a line at column 0 down to its
    closing line at column 0), with the doc comment above it.
    Falls back to a window of +-12 lines when no unit is found.
    """
    n, i = len(lines), line - 1
    low = path.lower()
    if low.endswith((".md", ".markdown")):
        heads = markdown_headings(lines)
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
                title = lines[s].strip().rstrip(":")
                e = s
                for k in range(s + 1, n):
                    if lines[k].strip() and (indent(lines[k]) or 0) <= base:
                        break
                    e = k
                while e > s and not lines[e].strip():  # drop trailing blank lines
                    e -= 1
                while s > 0 and lines[s - 1].startswith(m.group(1) + "@"):  # keep decorators
                    s -= 1
                return s + 1, e + 1, title
    elif not low.endswith((".json", ".yaml", ".yml", ".toml", ".txt", ".lock", ".sum", ".mod")):
        top = lambda k: lines[k][:1] not in ("", " ", "\t") and not COMMENT.match(lines[k])
        s = next((k for k in range(i, -1, -1) if top(k) and not re.match(r"^[)}\]]", lines[k])), None)
        if s is not None:
            e = s
            # A block opens when the line ends in a bracket, or leaves one unclosed (a signature
            # wrapped after a comma). The count ignores strings, which is fine for declarations.
            head = lines[s].rstrip()
            opens = head.endswith(("{", "(", "[")) or \
                sum(head.count(c) for c in "({[") > sum(head.count(c) for c in ")}]")
            for k in range(s + 1, n):
                if opens and CLOSER.match(lines[k]):
                    e = k
                    break
                if not opens and (top(k) or not lines[k].strip()):
                    break
                e = k
            if e >= i:
                while s > 0 and COMMENT.match(lines[s - 1]):  # keep the doc comment above it
                    s -= 1
                title = next((lines[k].strip() for k in range(s, e + 1) if not COMMENT.match(lines[k])), "")
                return s + 1, e + 1, title.rstrip("{(, ").strip()
    return max(1, line - 12), min(n, line + 12), ""


def snippet(repo, mb, head, path, line, side="new", max_rows=400):
    """The whole unit (function, type, doc section, scenario) around one line.

    side is "new" (a line at head) or "old" (a line at the base, for removed code).
    Returns {"kind", "side", "title", "start", "end", "rows": [[type, old, new, text]]}, rows
    including the lines removed or added inside the unit; start and end count lines on `side`.
    kind is "new", "changed", "removed", "context" or "unchanged".
    """
    rows = file_rows(repo, mb, head, path)
    col = 2 if side == "new" else 1
    lines = [r[3] for r in rows if r[col] is not None]
    if not 1 <= line <= len(lines):
        raise RefError(f"{path}:{line}: the file has {len(lines)} lines on the {side} side")
    start, end, title = unit_bounds(path, lines, line)
    idx = [k for k, r in enumerate(rows) if r[col] is not None and start <= r[col] <= end]
    window = rows[idx[0]:idx[-1] + 1]
    if len(window) > max_rows:  # very long unit: keep the part around the cited line
        hit = next(k for k, r in enumerate(window) if r[col] == line)
        lo = max(0, min(hit - max_rows // 3, len(window) - max_rows))
        window = window[lo:lo + max_rows]
    hit_row = next(r for r in rows if r[col] == line)
    if hit_row[0] == "-":
        kind = "removed"
    elif all(r[0] == "+" for r in rows):
        kind = "new"
    elif hit_row[0] == "+":
        kind = "changed"
    elif any(r[0] != " " for r in window):
        kind = "context"
    else:
        kind = "unchanged"
    return {"kind": kind, "side": side, "title": title, "start": start, "end": end,
            "rows": [list(r) for r in window]}


def github_repo_url(repo, pr_url):
    """https://github.com/<owner>/<repo> from the PR URL, else from the origin remote, else ""."""
    if pr_url:
        return re.sub(r"/pull/\d+/?$", "", pr_url)
    try:
        origin = git(repo, "remote", "get-url", "origin").strip()
    except subprocess.CalledProcessError:
        return ""
    m = re.match(r"^(?:https://|ssh://git@|git@)github\.com[:/]([^/]+)/(.+?)(?:\.git)?/?$", origin)
    return f"https://github.com/{m.group(1)}/{m.group(2)}" if m else ""


def changed_files(repo, mb, head):
    """[(path, add, del, status letter)], parsed from NUL-separated output so any path works."""
    status = {}
    parts = git(repo, "diff", "-z", "--name-status", "--no-renames", mb, head).split("\0")
    for k in range(0, len(parts) - 1, 2):
        status[parts[k + 1]] = parts[k]
    out = []
    for rec in git(repo, "diff", "-z", "--numstat", "--no-renames", mb, head).split("\0"):
        if not rec:
            continue
        a, d, path = rec.split("\t", 2)
        a, d = (0, 0) if a == "-" else (int(a), int(d))
        out.append((path, a, d, status.get(path, "M")))
    return out


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("repo")
    ap.add_argument("base")
    ap.add_argument("head")
    ap.add_argument("--pr-url", default="", help="https://github.com/<owner>/<repo>/pull/<n>")
    ap.add_argument("--repo-url", default="", help="override the GitHub repo URL used for file links")
    ap.add_argument("--refs", help="JSON list of [path, line] or [path, line, \"old\"]")
    args = ap.parse_args(argv)
    repo, pr_url = args.repo, args.pr_url.rstrip("/")
    mb = git(repo, "merge-base", args.base, args.head).strip()
    head_full = git(repo, "rev-parse", args.head).strip()

    files = []
    for path, a, d, st in changed_files(repo, mb, head_full):
        parent = str(PurePosixPath(path).parent)
        files.append({
            "path": path, "add": a, "del": d, "kind": kind(path),
            "status": {"A": "added", "D": "deleted"}.get(st, "modified"),
            "dir": "." if parent == "." else parent,
            "diff_url": f"{pr_url}/files#diff-{hashlib.sha256(path.encode()).hexdigest()}" if pr_url else "",
            # lines added or edited, and lines the PR diff shows (edits plus 3 lines of context)
            "changed": ranges(repo, mb, head_full, path, 0) if a else [],
            "shown": ranges(repo, mb, head_full, path, 3) if a else [],
        })
    deleted = {f["path"] for f in files if f["status"] == "deleted"}

    dirs = defaultdict(lambda: {"code": 0, "test": 0, "docs": 0, "config": 0, "files": 0})
    for f in files:
        dirs[f["dir"]][f["kind"]] += f["add"] + f["del"]
        dirs[f["dir"]]["files"] += 1

    # Merge commits (for example main merged into the branch) are noise in a review route.
    commits = []
    for c in git(repo, "rev-list", "--reverse", "--no-merges", f"{mb}..{head_full}").split():
        subject = git(repo, "log", "-1", "--format=%s", c).strip()
        a = d = n = 0
        for l in git(repo, "show", "--numstat", "--format=", c).splitlines():
            x, y, _ = l.split("\t", 2)
            n += 1
            if x != "-":
                a, d = a + int(x), d + int(y)
        commits.append({"sha": c[:7], "subject": subject, "add": a, "del": d, "files": n})
    merges = int(git(repo, "rev-list", "--merges", "--count", f"{mb}..{head_full}").strip())

    snippets, errors = {}, []
    if args.refs:
        with open(args.refs) as fh:
            refs = json.load(fh)
        for ref in refs:
            path, line = ref[0], int(ref[1])
            explicit_old = len(ref) > 2 and ref[2] == "old"
            side = "old" if explicit_old or path in deleted else "new"
            key = f"{path}:{line}:old" if explicit_old else f"{path}:{line}"
            try:
                snippets[key] = snippet(repo, mb, head_full, path, line, side)
            except RefError as e:
                errors.append(str(e))
            except subprocess.CalledProcessError:
                errors.append(f"{path}:{line}: no such file at {'the base' if side == 'old' else 'head'}")
    if errors:
        print("pr_facts: references that point at no line:\n  " + "\n  ".join(errors), file=sys.stderr)
        return 2

    totals = defaultdict(int)
    for f in files:
        totals[f["kind"]] += f["add"]
    print(json.dumps({
        "base": mb[:7], "base_full": mb, "head": head_full[:7], "head_full": head_full,
        "pr_url": pr_url, "repo_url": args.repo_url.rstrip("/") or github_repo_url(repo, pr_url),
        "totals": {"files": len(files), "add": sum(f["add"] for f in files),
                   "del": sum(f["del"] for f in files), "added_by_kind": totals},
        "dirs": [{"dir": k, **v} for k, v in sorted(dirs.items(), key=lambda kv: -sum(v for k2, v in kv[1].items() if k2 != "files"))],
        "files": sorted(files, key=lambda f: -(f["add"] + f["del"])),
        "commits": commits,
        "merges_skipped": merges,
        "snippets": snippets,
    }, indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main())
