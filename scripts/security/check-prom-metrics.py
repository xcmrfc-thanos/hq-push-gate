#!/usr/bin/env python3
"""Verify app-specific Prometheus metrics referenced in alert/recording rules exist in source code."""
from __future__ import annotations

import pathlib
import re
import sys

import yaml

ROOT = pathlib.Path(__file__).resolve().parents[2]
RULES_DIR = ROOT / "deploy/observability/prometheus/rules"
SOURCE_DIRS = ("services", "packages")
SOURCE_EXTS = {".go", ".java", ".py", ".ts", ".tsx", ".js", ".sql", ".proto", ".yaml", ".yml"}

APP_METRIC_RE = re.compile(
    r"\b((?:hq|ws|quote_push|notify|ingest|outbox|llm|rum|ai_query)_[a-z0-9_]+)\b"
)
HISTO_SUFFIX_RE = re.compile(r"_(?:bucket|sum|count|created)$")


def collect_rule_metrics() -> dict[str, set[str]]:
    metrics: dict[str, set[str]] = {}
    for path in sorted(RULES_DIR.glob("*.yml")):
        doc = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
        rel = path.relative_to(ROOT).as_posix()
        for group in doc.get("groups") or []:
            for rule in group.get("rules") or []:
                expr = rule.get("expr")
                if not expr:
                    continue
                for name in APP_METRIC_RE.findall(str(expr)):
                    metrics.setdefault(name, set()).add(rel)
    return metrics


def build_source_corpus() -> str:
    chunks: list[str] = []
    for dirname in SOURCE_DIRS:
        base = ROOT / dirname
        if not base.exists():
            continue
        for path in base.rglob("*"):
            if not path.is_file() or path.suffix not in SOURCE_EXTS:
                continue
            chunks.append(path.read_text(encoding="utf-8", errors="ignore"))
    return "\n".join(chunks)


def main() -> int:
    metrics = collect_rule_metrics()
    corpus = build_source_corpus()

    missing: list[str] = []
    for name in sorted(metrics):
        base = HISTO_SUFFIX_RE.sub("", name)
        if name not in corpus and base not in corpus:
            refs = ", ".join(sorted(metrics[name]))
            missing.append(f"{name} (base={base}) referenced in {refs}")

    if missing:
        print(
            f"ERROR: {len(missing)} Prometheus metric(s) not found in services/ or packages/:",
            file=sys.stderr,
        )
        for item in missing:
            print(f"  {item}", file=sys.stderr)
        return 1

    print(f"OK: verified {len(metrics)} app-specific Prometheus metrics across {RULES_DIR.relative_to(ROOT)}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
