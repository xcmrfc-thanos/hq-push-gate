#!/usr/bin/env python3
"""Forbid stale phase/remediation tags and old flat doc paths in active tracked files.

Exclusions:
- scripts/security/check-clean-v1.py (this gate itself)
- go.sum
- web/package-lock.json
- docs/plans/archive/** (inactive historical archive)
"""
from __future__ import annotations

import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
EXCLUDED_FILES = {
    "scripts/security/check-clean-v1.py",
    "go.sum",
    "web/package-lock.json",
}
EXCLUDED_PREFIXES = ("docs/plans/archive/",)

# Case-sensitive for phase codes so legitimate test user IDs ("u1", "u2", "u3") pass.
STALE_TAG_RE = re.compile(
    r"TODO\(B26-e2e\)|\b(?:B1[6-9]|B2[0-9]|U[0-3]|W1A|W3-A1|D10-[0-9]|(?i:openmodel))\b"
)
OLD_DOC_PATH_RE = re.compile(r"docs/(?:0[0-9]|1[0-4])-")
NEGATIVE_ASSERT_RE = re.compile(
    r"(?:assertFalse|assertNotIn|doesNotContain|not\.toContain)\s*\("
)
TEST_FILE_RE = re.compile(r"(?:\.test\.[^/]+$|^test_.*\.py$|Test\.java$|_test\.go$)")


def is_excluded(rel_path: str) -> bool:
    return rel_path in EXCLUDED_FILES or rel_path.startswith(EXCLUDED_PREFIXES)


def is_binary(data: bytes) -> bool:
    return b"\x00" in data[:8192]


def is_test_file(rel_path: str) -> bool:
    name = pathlib.PurePosixPath(rel_path).name
    return bool(TEST_FILE_RE.search(name))


def main() -> int:
    tracked = subprocess.check_output(
        ["git", "ls-files"],
        cwd=ROOT,
        text=True,
    ).splitlines()

    violations: list[str] = []
    checked = 0
    for rel in tracked:
        if is_excluded(rel):
            continue
        path = ROOT / rel
        if not path.is_file():
            continue
        raw = path.read_bytes()
        if is_binary(raw):
            continue
        checked += 1
        in_test = is_test_file(rel)
        text = raw.decode("utf-8", errors="ignore")
        for lineno, line in enumerate(text.splitlines(), 1):
            if in_test and NEGATIVE_ASSERT_RE.search(line):
                continue
            for label, pattern in (
                ("stale-tag", STALE_TAG_RE),
                ("old-doc-path", OLD_DOC_PATH_RE),
            ):
                for match in pattern.finditer(line):
                    token = match.group(0)
                    violations.append(f"{rel}:{lineno}: [{label}:{token}] {line.strip()[:120]}")

    if violations:
        print(
            f"ERROR: found {len(violations)} stale v1.0.0 reference(s):",
            file=sys.stderr,
        )
        for item in violations:
            print(f"  {item}", file=sys.stderr)
        return 1

    print(f"OK: checked {checked} tracked text files, 0 stale tags or old flat doc paths.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
