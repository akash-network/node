#!/usr/bin/env python3
"""Require actual passing tests in a go test -json result, including subtests."""

import json
from pathlib import Path
import sys


def require_passes(path, expected):
    passed = set()
    problems = []
    for number, line in enumerate(Path(path).read_text().splitlines(), 1):
        try:
            event = json.loads(line)
        except json.JSONDecodeError as error:
            raise ValueError(f"invalid test JSON at line {number}") from error
        if not isinstance(event, dict):
            raise ValueError(f"invalid test event at line {number}")
        name = event.get("Test")
        action = event.get("Action")
        if action in ("fail", "skip"):
            problems.append(f"{action}: {event.get('Package', '')}/{name or ''}")
        if action == "pass" and isinstance(name, str):
            passed.add(name)
    problems.extend(f"no PASS for {name}" for name in expected if name not in passed)
    if problems:
        raise ValueError("; ".join(problems))
    return passed


if __name__ == "__main__":
    if len(sys.argv) < 3:
        sys.exit("usage: results.py RESULTS.json TEST [TEST ...]")
    try:
        require_passes(sys.argv[1], sys.argv[2:])
    except (OSError, ValueError) as error:
        sys.exit(str(error))
