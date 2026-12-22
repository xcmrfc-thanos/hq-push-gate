#!/usr/bin/env python3
"""校验仓库活跃 Markdown 文档中的相对链接是否存在断链（防重构与文档漂移）。

检查范围：
- 根目录 README.md、CHANGELOG.md
- docs/**/*.md（排除只读历史归档 docs/plans/archive/**）
- deploy/**/*.md

忽略规则：
- 外链（http://、https://、mailto:）与纯页内锚点（#...）
- 围栏代码块（``` ... ```）与行内代码（`...`）内的示例文本
"""
from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
LINK_RE = re.compile(r"!?\[[^\]]*\]\(([^)]+)\)")
INLINE_CODE_RE = re.compile(r"`[^`]*`")


def iter_doc_files() -> list[pathlib.Path]:
    files: list[pathlib.Path] = []
    for name in ("README.md", "CHANGELOG.md"):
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


def check_file(path: pathlib.Path) -> list[str]:
    errors: list[str] = []
    in_fence = False
    rel_src = path.relative_to(ROOT).as_posix()
    for lineno, raw_line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        stripped = raw_line.lstrip()
        if stripped.startswith("```") or stripped.startswith("~~~"):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        line = INLINE_CODE_RE.sub("", raw_line)
        for match in LINK_RE.finditer(line):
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
        print(f"ERROR: found {len(all_errors)} broken markdown link(s):", file=sys.stderr)
        for err in all_errors:
            print(f"  {err}", file=sys.stderr)
        return 1
    print(f"OK: checked {len(files)} markdown files, 0 broken relative links.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
