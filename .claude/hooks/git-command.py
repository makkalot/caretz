"""Validate inline Git and GitHub message commands without executing them."""

import os
import re
import shlex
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


def safe_git(args, compound):
    args = iter(args)
    for arg in args:
        if arg == "-C":
            # The directory operand can itself be named "commit".
            next(args, None)
        elif arg == "--no-pager":
            continue
        elif arg == "commit":
            return not compound and safe_commit(args)
        elif arg.startswith("-"):
            # Unknown global options can alter commit behavior before the
            # subcommand's own option checks, for example via Git config.
            return "commit" not in args
        else:
            break
    return True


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
        if executable == "git" and not safe_git(args, compound):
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


def strip_shell_comments(command):
    # shlex treats # inside an unquoted word as starting a comment too.
    # Strip only shell comments, keeping literal hashes and quoted text.
    result = []
    quote = None
    word_start = True
    chars = iter(command)
    for char in chars:
        if char == "\\" and quote != "'":
            following = next(chars, "")
            if following != "\n":
                result.extend((char, following))
                word_start = False
            continue
        if quote is not None:
            if char == quote:
                quote = None
        elif char in "\"'":
            quote = char
            word_start = False
        elif char == "#" and word_start:
            if "\n" in chars:
                result.append("\n")
            continue
        else:
            word_start = char in " \t\n;|&()<>"
        result.append(char)
    return "".join(result)


try:
    lexer = shlex.shlex(strip_shell_comments(sys.stdin.read()), posix=True, punctuation_chars=True)
    lexer.whitespace_split = True
    lexer.commenters = ""
    words = list(lexer)
except ValueError:
    sys.exit(1)

sys.exit(0 if safe_inline(words) else 1)
