#!/usr/bin/env python3
"""Ensure zero integer SQL comparisons (= 0/1, != 0/1, <> 0/1) on PostgreSQL boolean columns.

Columns checked:
- allow_sms
- enabled
- is_st
- trading_hours_only
- delivered
- push_subscribe_changed
"""
from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
SCAN_DIRS = ("services", "scripts")
SELF_REL = "scripts/security/check-pg-bool-sql.py"

PG_BOOL_COLUMNS = (
    "allow_sms",
    "enabled",
    "is_st",
    "trading_hours_only",
    "delivered",
    "push_subscribe_changed",
)
BAD_CMP_RE = re.compile(
    r"\b(?:" + "|".join(PG_BOOL_COLUMNS) + r")\s*(?:=|!=|<>)\s*[01]\b",
    re.IGNORECASE,
)
NEGATIVE_ASSERT_RE = re.compile(
    r"(?:assertFalse|assertNotIn|doesNotContain|not\.toContain)\s*\("
)


def is_binary(data: bytes) -> bool:
    return b"\x00" in data[:8192]


def is_test_file(rel_path: str) -> bool:
    lower = rel_path.lower()
    name = pathlib.PurePosixPath(lower).name
    return "/test/" in lower or "/tests/" in lower or "test" in name


def main() -> int:
    violations: list[str] = []
    checked = 0
    for dirname in SCAN_DIRS:
        base = ROOT / dirname
        if not base.exists():
            continue
        for path in sorted(base.rglob("*")):
            if not path.is_file():
                continue
            rel = path.relative_to(ROOT).as_posix()
            if rel == SELF_REL:
                continue
            raw = path.read_bytes()
            if is_binary(raw):
                continue
            checked += 1
            text = raw.decode("utf-8", errors="ignore")
            in_test = is_test_file(rel)
            for lineno, line in enumerate(text.splitlines(), 1):
                if not BAD_CMP_RE.search(line):
                    continue
                if in_test and NEGATIVE_ASSERT_RE.search(line):
                    continue
                violations.append(f"{rel}:{lineno}: {line.strip()[:120]}")

    if violations:
        print(
            f"ERROR: found {len(violations)} integer comparison(s) on PG boolean column(s):",
            file=sys.stderr,
        )
        for item in violations:
            print(f"  {item}", file=sys.stderr)
        return 1

    print(f"OK: checked {checked} files under services/ and scripts/, 0 PG boolean integer SQL comparisons.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
