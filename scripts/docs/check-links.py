#!/usr/bin/env python3
"""Validate active Markdown docs for broken links, stale backticked repo paths, and removed paths.

Scope:
- README.md, CHANGELOG.md, web/README.md
- docs/**/*.md (excluding docs/plans/archive/**)
- deploy/**/*.md

Checks:
1. Relative Markdown links [text](url) resolve to existing files/directories.
2. Backticked repo-relative paths (docs/..., deploy/..., scripts/..., services/..., packages/...,
   web/..., migrations/..., proto/...) exist unless they contain glob/template placeholders.
3. Forbid stale references to removed paths: .gitee/, infra/terraform, docs/plans/archive.
"""
from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
INLINE_CODE_RE = re.compile(r"`([^`]+)`")
REPO_PATH_RE = re.compile(
    r"^(?:docs|deploy|scripts|services|packages|web|migrations|proto)/[^\s`'\")]+"
)
PLACEHOLDER_CHARS = ("*", "<", ">", "{", "}", "$", "?", "=", "|")
FORBIDDEN_PATTERNS = (
    (".gitee/", re.compile(r"\.gitee/")),
    ("infra/terraform", re.compile(r"infra/terraform")),
    ("docs/plans/archive", re.compile(r"docs/plans/archive")),
)


def iter_doc_files() -> list[pathlib.Path]:
    files: list[pathlib.Path] = []
    for name in ("README.md", "CHANGELOG.md", "web/README.md"):
        p = ROOT / name
        if p.exists():
            files.append(p)
    docs_dir = ROOT / "docs"
    if docs_dir.exists():
        for p in sorted(docs_dir.rglob("*.md")):
            rel = p.relative_to(ROOT).as_posix()
            if rel.startswith("docs/plans/archive/"):
                continue
            files.append(p)
    deploy_dir = ROOT / "deploy"
    if deploy_dir.exists():
        files.extend(sorted(deploy_dir.rglob("*.md")))
    return files


def check_backticked_path(raw_code: str, rel_src: str, lineno: int) -> str | None:
    token = raw_code.strip().split()[0] if raw_code.strip() else ""
    if not token:
        return None
    if not REPO_PATH_RE.match(token):
        return None
    if "..." in token or any(ch in token for ch in PLACEHOLDER_CHARS):
        return None
    # Strip trailing punctuation and optional #anchor / :line suffix.
    cleaned = token.split("#", 1)[0].split(":", 1)[0].rstrip(".,;)")
    if not cleaned:
        return None
    resolved = (ROOT / cleaned).resolve()
    if not resolved.exists():
        return f"{rel_src}:{lineno}: missing repo path -> `{token}`"
    return None


def check_file(path: pathlib.Path) -> list[str]:
    errors: list[str] = []
    in_fence = False
    rel_src = path.relative_to(ROOT).as_posix()
    for lineno, raw_line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        stripped = raw_line.lstrip()
        if stripped.startswith(("```", "~~~")):
            in_fence = not in_fence
            continue
        if in_fence:
            continue

        for label, pattern in FORBIDDEN_PATTERNS:
            if pattern.search(raw_line):
                errors.append(f"{rel_src}:{lineno}: forbidden path reference -> {label}")

        for match in INLINE_CODE_RE.finditer(raw_line):
            err = check_backticked_path(match.group(1), rel_src, lineno)
            if err:
                errors.append(err)

        line_no_code = INLINE_CODE_RE.sub("", raw_line)
        for match in LINK_RE.finditer(line_no_code):
            raw_target = match.group(1).strip()
            if not raw_target:
                continue
            target = raw_target.split()[0].strip("<>")
            if target.startswith(("http://", "https://", "mailto:", "tel:", "#")):
                continue
            path_part = target.split("#", 1)[0]
            if not path_part:
                continue
            resolved = (path.parent / path_part).resolve()
            if not resolved.exists():
                errors.append(f"{rel_src}:{lineno}: broken link -> {target}")
    return errors


def main() -> int:
    files = iter_doc_files()
    all_errors: list[str] = []
    for f in files:
        all_errors.extend(check_file(f))
    if all_errors:
        print(f"ERROR: found {len(all_errors)} doc link/path issue(s):", file=sys.stderr)
        for err in all_errors:
            print(f"  {err}", file=sys.stderr)
        return 1
    print(f"OK: checked {len(files)} markdown files, 0 broken links or forbidden paths.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
