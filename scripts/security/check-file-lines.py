#!/usr/bin/env python3
"""Enforce max 600 lines on all tracked text files in the repository.

Allowlist:
- web/package-lock.json
- packages/contract/go/hq/v1/*.pb.go
"""
from __future__ import annotations

import fnmatch
import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
MAX_LINES = 600
ALLOWLIST_GLOBS = (
    "web/package-lock.json",
    "packages/contract/go/hq/v1/*.pb.go",
)


def is_allowlisted(rel_path: str) -> bool:
    return any(fnmatch.fnmatch(rel_path, pattern) for pattern in ALLOWLIST_GLOBS)


def is_binary(data: bytes) -> bool:
    return b"\x00" in data[:8192]


def count_lines(data: bytes) -> int:
    if not data:
        return 0
    return data.count(b"\n") + (0 if data.endswith(b"\n") else 1)


def main() -> int:
    tracked = subprocess.check_output(
        ["git", "ls-files"],
        cwd=ROOT,
        text=True,
    ).splitlines()

    violations: list[tuple[int, str]] = []
    checked = 0
    for rel in tracked:
        if is_allowlisted(rel):
            continue
        path = ROOT / rel
        if not path.is_file():
            continue
        raw = path.read_bytes()
        if is_binary(raw):
            continue
        checked += 1
        lines = count_lines(raw)
        if lines > MAX_LINES:
            violations.append((lines, rel))

    if violations:
        print(
            f"ERROR: {len(violations)} file(s) exceed {MAX_LINES} lines:",
            file=sys.stderr,
        )
        for lines, rel in sorted(violations, reverse=True):
            print(f"  {lines:5d}  {rel}", file=sys.stderr)
        return 1

    print(f"OK: checked {checked} tracked text files, all <= {MAX_LINES} lines.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
