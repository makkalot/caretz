"""Inspect Git command arguments without executing the command."""

import os
import re
import shlex
import subprocess
import sys


def has_commit_file_option(tokens):
    # Find commit invocations, including Git with global options.
    for index, token in enumerate(tokens):
        if os.path.basename(token) != "git":
            continue
        args = iter(tokens[index + 1 :])
        for arg in args:
            if re.fullmatch(r"[;|&()]+", arg):
                break
            if arg == "commit":
                break
        else:
            continue
        if arg != "commit":
            continue
        for arg in args:
            if arg == "--" or re.fullmatch(r"[;|&()]+", arg):
                break
            if arg in ("--message", "--reuse-message", "--reedit-message") or re.fullmatch(
                r"-[aeinopqsvz]*[mCc]", arg
            ):
                next(args, None)
                continue
            option = arg.split("=", 1)[0]
            if option.startswith("--") and len(option) > 2 and any(
                name.startswith(option)
                for name in ("--file", "--template", "--pathspec-from-file")
            ):
                return True
            if re.match(r"-[aeinopqsvz]*[Ft]", option):
                return True
    return False


def has_github_body_file_option(tokens):
    for index, token in enumerate(tokens):
        if os.path.basename(token) != "gh" or index + 2 >= len(tokens):
            continue
        group, action = tokens[index + 1 : index + 3]
        if group not in ("pr", "issue") or action not in ("create", "edit", "comment", "review"):
            continue
        args = iter(tokens[index + 3 :])
        for arg in args:
            if arg == "--" or re.fullmatch(r"[;|&()]+", arg):
                break
            if arg in ("-b", "--body", "-t", "--title"):
                next(args, None)
                continue
            if arg.split("=", 1)[0] == "--body-file" or re.match(r"-[acdefrwy]*F", arg):
                return True
    return False


def safe_push(args, root):
    options = {
        "-n", "--dry-run", "-q", "--quiet", "-v", "--verbose",
        "--porcelain", "--atomic", "--force-with-lease",
        "-u", "--set-upstream", "--tags", "--follow-tags",
    }
    positionals = []
    for arg in args:
        if arg.startswith("-"):
            if arg not in options:
                return False
        else:
            positionals.append(arg)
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
    sys.exit(has_commit_file_option(words) or has_github_body_file_option(words))
if words[:2] == ["git", "push"]:
    sys.exit(0 if safe_push(words[2:], sys.argv[2]) else 1)
if words[:2] == ["git", "commit"] or words[:3] == ["git", "reset", "--hard"]:
    sys.exit(has_commit_file_option(words))
sys.exit(1)
