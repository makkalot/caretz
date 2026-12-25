#!/usr/bin/env python3
"""Tests for pr_facts.py. Run: python3 -I .claude/skills/pr-visual-review/scripts/test_pr_facts.py"""
import contextlib
import importlib.util
import io
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location("pr_facts", HERE / "pr_facts.py")
assert spec and spec.loader
pf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(pf)


class UnitBounds(unittest.TestCase):
    def test_go_wrapped_signature_is_one_unit(self):
        go = ["package x", "", "// Foo does a thing.", "func Foo(", "\ta int,", "\tb string,",
              ") error {", "\tif a > 0 {", "\t\treturn nil", "\t}", "\treturn nil", "}", "", "func Bar() {}"]
        self.assertEqual(pf.unit_bounds("x.go", go, 9), (3, 12, "func Foo"))

    def test_go_signature_wrapped_after_comma(self):
        go = ["package x", "", "func New(a int, b string,", "\tc bool) (*T, error) {", "\tx := 1",
              "", "\treturn &T{", "\t\tx: x,", "\t}, nil", "}", "", "func Other() {}"]
        self.assertEqual(pf.unit_bounds("x.go", go, 8), (3, 10, "func New(a int, b string"))

    def test_go_var_block(self):
        go = ["package x", "", "var (", "\ta = 1", "\tb = 2", ")", "", "func F() {}"]
        self.assertEqual(pf.unit_bounds("x.go", go, 4), (3, 6, "var"))

    def test_js_call_closed_with_paren_semicolon(self):
        js = ["describe('x', () => {", "  it('y', () => {", "    expect(1)", "  })", "});", "", "foo()"]
        self.assertEqual(pf.unit_bounds("a.test.js", js, 3)[:2], (1, 5))

    def test_markdown_ignores_hash_comments_in_fences(self):
        md = ["# Title", "intro", "## Setup", "```sh", "# install deps", "make setup", "```",
              "more setup text", "## Next", "x"]
        self.assertEqual(pf.unit_bounds("a.md", md, 8), (3, 8, "## Setup"))

    def test_markdown_tilde_fence_holds_backticks(self):
        md = ["## A", "~~~", "```", "# not a heading", "~~~", "text", "## B"]
        self.assertEqual(pf.unit_bounds("a.md", md, 6), (1, 6, "## A"))

    def test_python_keeps_decorators(self):
        py = ["import x", "", "@app.route('/')", "@login_required", "def index():", "    return 1", "", "y = 2"]
        self.assertEqual(pf.unit_bounds("a.py", py, 6), (3, 6, "def index()"))

    def test_fallback_window(self):
        self.assertEqual(pf.unit_bounds("a.json", ["{}"] * 40, 20), (8, 32, ""))


def sh(repo, *args):
    subprocess.run(["git", "-C", repo, *args], check=True, capture_output=True)


class EndToEnd(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        r = self.repo = self.tmp.name
        sh(r, "init", "-q", "-b", "main")
        sh(r, "config", "user.email", "t@example.com")
        sh(r, "config", "user.name", "t")
        sh(r, "remote", "add", "origin", "git@github.com:acme/widgets.git")
        self.write("gone.go", "package x\n\nfunc Gone() {\n\treturn\n}\n")
        self.write("keep.go", "package x\n\nfunc Keep() int {\n\treturn 1\n}\n")
        sh(r, "add", "-A"); sh(r, "commit", "-qm", "base")
        sh(r, "checkout", "-qb", "feat")
        os.remove(os.path.join(r, "gone.go"))
        self.write("keep.go", "package x\n\nfunc Keep() int {\n\treturn 2\n}\n")
        self.write("dír/ünï.md", "# Hi\n\ntext\n")
        sh(r, "add", "-A"); sh(r, "commit", "-qm", "change")
        sh(r, "checkout", "-q", "main"); self.write("other.txt", "x\n")
        sh(r, "add", "-A"); sh(r, "commit", "-qm", "main moves")
        sh(r, "checkout", "-q", "feat"); sh(r, "merge", "-q", "--no-edit", "main")

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, rel, text):
        p = Path(self.repo, rel)
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)

    def run_facts(self, refs=None):
        argv = [self.repo, "main", "feat"]  # main is merged into feat, so the merge base is main
        if refs is not None:
            path = os.path.join(self.tmp.name, "..refs.json")
            Path(path).write_text(json.dumps(refs))
            argv += ["--refs", path]
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            code = pf.main(argv)
        return code, out.getvalue(), err.getvalue()

    def test_facts(self):
        code, out, _ = self.run_facts([["gone.go", 4], ["keep.go", 4], ["keep.go", 4, "old"], ["dír/ünï.md", 3]])
        self.assertEqual(code, 0)
        facts = json.loads(out)
        paths = {f["path"]: f["status"] for f in facts["files"]}
        self.assertEqual(paths["dír/ünï.md"], "added")  # non-ASCII path, not git-quoted
        self.assertEqual(paths["gone.go"], "deleted")
        self.assertEqual(facts["repo_url"], "https://github.com/acme/widgets")
        self.assertEqual([c["subject"] for c in facts["commits"]], ["change"])
        self.assertEqual(facts["merges_skipped"], 1)
        s = facts["snippets"]
        self.assertEqual((s["gone.go:4"]["kind"], s["gone.go:4"]["side"], s["gone.go:4"]["title"]),
                         ("removed", "old", "func Gone()"))
        self.assertEqual(s["keep.go:4"]["kind"], "changed")
        self.assertEqual(s["keep.go:4:old"]["kind"], "removed")
        self.assertEqual(s["dír/ünï.md:3"]["title"], "# Hi")

    def test_framework(self):
        r = self.repo
        sh(r, "checkout", "-q", "main")
        self.write("e2e/features/a.feature", "Feature: Asking\n\n  # Test: TestKeep (e2e/a_test.go)\n"
                   "  Scenario: kept\n    Given x\n\n  # Test: TestGone (e2e/a_test.go)\n"
                   "  Scenario: dropped\n    Given y\n")
        self.write("REVIEW.md", "# Rules\n\n## Severity\nold\n\n## Gone\nz\n")
        self.write(".claude/settings.json", json.dumps({"permissions": {"allow": ["Bash(ls)"]}}))
        self.write("internal/codecheck/rule_test.go", 'package c\n\nvar ex = map[string]string{\n'
                   '\t"a.F": "old reason",\n}\n')
        sh(r, "add", "-A"); sh(r, "commit", "-qm", "framework base")
        sh(r, "checkout", "-q", "feat"); sh(r, "merge", "-q", "--no-edit", "main")
        self.write("e2e/features/a.feature", "Feature: Asking\n\n  # Test: TestKeep (e2e/a_test.go)\n"
                   "  Scenario: kept\n    Given x changed\n\n  # Test: TestNew (e2e/a_test.go)\n"
                   "  Scenario: added\n    Given z\n")
        self.write("REVIEW.md", "# Rules\n\n## Severity\nnew\n\n## Added\nw\n")
        self.write(".claude/settings.json", json.dumps({
            "permissions": {"allow": ["Bash(ls)", "Bash(python3 *)"], "defaultMode": "auto"},
            "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "bash stop.sh"}]}]}}))
        self.write("internal/codecheck/rule_test.go", 'package c\n\nvar ex = map[string]string{\n'
                   '\t"b.G": "new reason",\n}\n\nfunc TestRule(t *testing.T) {}\n')
        self.write("internal/sandbox/x_darwin_test.go", "package s\n\n// parity: policy.read-only\n"
                   "func TestRO(t *testing.T) {}\n")
        sh(r, "add", "-A"); sh(r, "commit", "-qm", "framework change")
        code, out, _ = self.run_facts()
        self.assertEqual(code, 0)
        fw = json.loads(out)["framework"]
        self.assertEqual(fw["hooks"]["files"], [])
        feat = fw["scenarios"]["features"][0]
        self.assertEqual(feat["feature"], "Asking")
        self.assertEqual(feat["added"], [{"title": "added", "line": 8, "test": "TestNew"}])
        self.assertEqual(feat["removed"], [{"title": "dropped", "old_line": 8, "test": "TestGone"}])
        self.assertEqual(feat["changed"], [{"title": "kept", "line": 4}])
        sec = fw["review_rules"]["sections"][0]
        self.assertEqual(([s["title"] for s in sec["added"]], [s["title"] for s in sec["removed"]],
                          [s["title"] for s in sec["changed"]]), (["## Added"], ["## Gone"], ["## Severity"]))
        st = fw["permissions"]["settings"]
        self.assertEqual(st["permissions"]["allow"], {"added": ["Bash(python3 *)"], "removed": []})
        self.assertEqual(st["permissions"]["defaultMode"], {"before": None, "after": "auto"})
        self.assertEqual(st["hooks"]["added"], [{"event": "Stop", "matcher": "", "command": "bash stop.sh"}])
        g = fw["code_guards"]
        self.assertEqual([(e["name"], e["reason"]) for e in g["exceptions_added"]], [("b.G", "new reason")])
        self.assertEqual([e["name"] for e in g["exceptions_removed"]], ["a.F"])
        self.assertEqual([t["name"] for t in g["tests_added"]], ["TestRule"])
        self.assertEqual(fw["sandbox"]["parity_added"],
                         [{"path": "internal/sandbox/x_darwin_test.go", "line": 3, "tags": ["policy.read-only"]}])

    def test_framework_area(self):
        for path, area in [("e2e/hooks_test.go", "scenarios"), ("internal/hooks/trust.go", "hooks"),
                           ("internal/app/hooks.go", "hooks"), ("internal/tools/permissions.go", "permissions"),
                           ("internal/app/trust.go", "permissions"), (".claude/hooks/guard-bash.sh", "hooks"),
                           (".claude/skills/review-e2e/SKILL.md", "review_rules"), ("Makefile", "code_guards"),
                           (".github/workflows/ci.yml", "code_guards"), ("internal/agent/loop.go", "")]:
            self.assertEqual(pf.framework_area(path), area, path)

    def test_bad_refs_are_reported_together(self):
        code, out, err = self.run_facts([["keep.go", 99], ["nope.go", 1]])
        self.assertEqual((code, out), (2, ""))
        self.assertIn("keep.go:99: the file has 5 lines", err)
        self.assertIn("nope.go:1: no such file", err)


if __name__ == "__main__":
    unittest.main()
