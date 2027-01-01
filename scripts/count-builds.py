#!/usr/bin/env python3
"""Count the commands that build or test, and how many of them the compiler refused.

Usage: scripts/count-builds.py LOG_FOLDER

LOG_FOLDER has the session logs of Claude Code (*.jsonl). Each command belongs to the first commit on
main after it, because the logs don't say which pull request they are for. Commands after the last
commit are under "not merged yet". The output has only numbers and the subjects of commits, never
commands or other contents of the logs.
"""

import collections
import glob
import json
import os
import re
import subprocess
import sys

# A command that builds, checks or tests, and the output when the compiler refused the code.
LANGUAGES = {
    "Rust": (
        re.compile(r"\bcargo (build|check|clippy|test|run)|make (build|lint|test|check)\b"),
        re.compile(r"error\[E\d+\]|could not compile"),
    ),
    "Blood": (
        re.compile(r"(\bblood|\$B|\$BLOOD|\$\{BLOOD\}) (build|check|lint|test|run)\b|make blood-"),
        re.compile(r"\] rejected|unsupported ownership|definition\(s\) refused"),
    ),
}


def merges():
    """Return the time (UTC) and the subject of each commit on main, oldest first."""
    log = subprocess.run(
        ["git", "log", "--first-parent", "--reverse", "--format=%cd%x09%s"]
        + ["--date=format-local:%Y-%m-%dT%H:%M:%S", "main"],
        cwd=os.path.dirname(os.path.abspath(__file__)),
        env={**os.environ, "TZ": "UTC"},
        check=True,
        capture_output=True,
        text=True,
    )
    return [line.split("\t", 1) for line in log.stdout.splitlines()]


def text_of(content):
    """Return the text of a tool result, which is a text or a list of parts."""
    if isinstance(content, str):
        return content
    return " ".join(part.get("text", "") for part in content or [] if isinstance(part, dict))


def commands(path):
    """Yield the time, the command and the output of each finished shell command in a log."""
    started = {}
    with open(path, encoding="utf-8", errors="replace") as log:
        for line in log:
            try:
                entry = json.loads(line)
            except ValueError:
                continue
            content = (entry.get("message") or {}).get("content")
            # Entries without a time are copies of what was sent to the model.
            if not isinstance(content, list) or "timestamp" not in entry:
                continue
            for part in content:
                if part.get("type") == "tool_use" and part.get("name") == "Bash":
                    started[part["id"]] = (entry["timestamp"], part["input"].get("command", ""))
                elif part.get("type") == "tool_result" and part.get("tool_use_id") in started:
                    yield *started.pop(part["tool_use_id"]), text_of(part.get("content"))


def main():
    """Print one line per pull request and language."""
    if len(sys.argv) != 2 or not os.path.isdir(sys.argv[1]):
        sys.exit("usage: scripts/count-builds.py LOG_FOLDER")
    commits = merges()
    order = [subject for _, subject in commits] + ["not merged yet"]
    counts = collections.defaultdict(lambda: [0, 0])
    for path in glob.glob(os.path.join(sys.argv[1], "*.jsonl")):
        for time, command, output in commands(path):
            subject = next((s for end, s in commits if time <= end), order[-1])
            for language, (builds, refused) in LANGUAGES.items():
                if builds.search(command):
                    counts[subject, language][0] += 1
                    counts[subject, language][1] += bool(refused.search(output))
    for subject in order:
        for language in LANGUAGES:
            if (subject, language) in counts:
                total, refused = counts[subject, language]
                print(f"{language}: {total} builds or tests, {refused} refused. {subject}")


if __name__ == "__main__":
    main()
