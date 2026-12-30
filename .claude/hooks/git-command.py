"""Inspect Git command arguments without executing the command."""

import os
import re
import shlex
import subprocess
import sys


def positionals_for(args, flags, value_options=()):
    """Return operands, or None for options outside the exact allowlist."""
    positionals = []
    args = iter(args)
    for arg in args:
        if not arg.startswith("-"):
            positionals.append(arg)
        elif arg not in flags:
            name, equals, _ = arg.partition("=")
            if name not in value_options or (equals and not name.startswith("--")):
                return None
            if not equals and next(args, None) is None:
                return None
    return positionals


def safe_commit(args):
    flags = {
        "-a", "--all", "--amend", "--allow-empty", "--allow-empty-message",
        "--dry-run", "--no-edit", "-q", "--quiet", "-s", "--signoff",
        "-v", "--verbose",
    }
    return positionals_for(args, flags, {"-m", "--message", "--author", "--date"}) is not None


def safe_reset(args):
    refs = positionals_for(args, {"-q", "--quiet"})
    return refs is not None and (
        not refs or (len(refs) == 1 and re.fullmatch(r"[A-Za-z0-9_./@~^+-]+", refs[0]))
    )


def safe_github(action, args):
    flags = {
        "-d", "--draft", "-f", "--fill", "--fill-first", "--fill-verbose",
        "--edit-last", "--create-if-none",
    }
    value_options = {
        "-b", "--body", "-t", "--title", "-l", "--label", "--add-label",
        "--remove-label", "-B", "--base", "-H", "--head", "-R", "--repo",
        "-r", "--reviewer", "-m", "--milestone", "-p", "--project",
        "--assignee", "--add-assignee", "--remove-assignee",
    }
    if action == "review":
        flags |= {"-a", "--approve", "-c", "--comment", "-r", "--request-changes"}
    else:
        value_options.add("-a")
    return positionals_for(args, flags, value_options) is not None


def safe_inline(tokens):
    for index, token in enumerate(tokens):
        executable = os.path.basename(token)
        if executable not in {"git", "gh"}:
            continue
        args = []
        compound = False
        for arg in tokens[index + 1 :]:
            if re.fullmatch(r"[;|&()]+", arg):
                compound = True
                break
            args.append(arg)
        if executable == "git" and "commit" in args:
            if compound or not safe_commit(args[args.index("commit") + 1 :]):
                return False
        if executable == "gh":
            for i, (group, action) in enumerate(zip(args, args[1:])):
                if group in {"pr", "issue"} and action in {"create", "edit", "comment", "review"}:
                    if positionals_for(args[:i], set(), {"-R", "--repo"}) != []:
                        return False
                    if compound or not safe_github(action, args[i + 2 :]):
                        return False
                    break
    return True


def safe_push(args, root):
    options = {
        "-n", "--dry-run", "-q", "--quiet", "-v", "--verbose",
        "--porcelain", "--atomic", "--force-with-lease",
        "-u", "--set-upstream", "--tags", "--follow-tags",
    }
    positionals = positionals_for(args, options)
    if not positionals:
        # An implicit destination depends on branch and user configuration.
        return False
    remote, *refspecs = positionals
    # An explicit destination must be a named remote, not a transport URL.
    if not re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9._-]*", remote):
        return False
    if not all(
        re.fullmatch(r"\+?[A-Za-z0-9_./-]+(?::[A-Za-z0-9_./-]+)?", ref)
        for ref in refspecs
    ):
        return False
    remotes = subprocess.run(
        ["git", "-C", root, "remote"], capture_output=True, text=True, check=False
    )
    return remotes.returncode == 0 and remote in remotes.stdout.splitlines()


command = sys.stdin.read()
try:
    lexer = shlex.shlex(command, posix=True, punctuation_chars=True)
    lexer.whitespace_split = True
    lexer.commenters = ""
    words = list(lexer)
except ValueError:
    sys.exit(1)

if sys.argv[1] == "inline":
    sys.exit(0 if safe_inline(words) else 1)
if words[:2] == ["git", "push"]:
    sys.exit(0 if safe_push(words[2:], sys.argv[2]) else 1)
if words[:2] == ["git", "commit"]:
    sys.exit(0 if safe_commit(words[2:]) else 1)
if words[:3] == ["git", "reset", "--hard"]:
    sys.exit(0 if safe_reset(words[3:]) else 1)
sys.exit(1)
