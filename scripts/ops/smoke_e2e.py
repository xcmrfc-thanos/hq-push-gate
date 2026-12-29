#!/usr/bin/env python3
"""End-to-end smoke verification CLI (stdlib only; zero third-party dependencies).

Usage:
  python3 scripts/ops/smoke_e2e.py --help
  python3 scripts/ops/smoke_e2e.py --dry-run
  python3 scripts/ops/smoke_e2e.py --mode lite
  python3 scripts/ops/smoke_e2e.py --mode full --webhook-url https://example.com/hook
"""
from __future__ import annotations

import argparse
import sys
from pathlib import Path

_SCRIPT_DIR = Path(__file__).resolve().parent
if str(_SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(_SCRIPT_DIR))

from smoke.config import DEFAULT_TIMEOUT, Config  # noqa: E402
from smoke.runner import run_dry_run, run_live  # noqa: E402


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="smoke_e2e.py",
        description=(
            "End-to-end smoke verification (stdlib only): infrastructure probes, "
            "service /healthz & /readyz, AIQuery, rules/radars/template preview, "
            "and notify trace/webhook checks."
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "Examples:\n"
            "  python3 scripts/ops/smoke_e2e.py --dry-run\n"
            "  python3 scripts/ops/smoke_e2e.py --mode lite\n"
            "  python3 scripts/ops/smoke_e2e.py --mode full --webhook-url https://example.com/hook\n"
            "\nExit codes: 0 all passed/skipped; 1 failure(s); 2 invalid arguments."
        ),
    )
    parser.add_argument(
        "--mode",
        choices=("lite", "full"),
        default="lite",
        help="lite: notify optional (default); full: notify required",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Print planned checks without network I/O",
    )
    parser.add_argument(
        "--timeout",
        type=float,
        default=DEFAULT_TIMEOUT,
        help=f"Per-request timeout in seconds (default {DEFAULT_TIMEOUT})",
    )
    parser.add_argument("--ai-url", default="", help="Override ai-query base URL")
    parser.add_argument("--biz-url", default="", help="Override biz-service base URL")
    parser.add_argument("--notify-url", default="", help="Override notify base URL")
    parser.add_argument("--ch-url", default="", help="Override ClickHouse HTTP base URL")
    parser.add_argument("--pg-host", default="", help="Override PostgreSQL host")
    parser.add_argument("--pg-port", type=int, default=0, help="Override PostgreSQL port")
    parser.add_argument("--redis-host", default="", help="Override Redis host")
    parser.add_argument("--redis-port", type=int, default=0, help="Override Redis port")
    parser.add_argument("--webhook-url", default="", help="Public HTTPS webhook target for notify ping")
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    cfg = Config.from_args(args)
    if cfg.dry_run:
        return run_dry_run(cfg)
    return run_live(cfg)


if __name__ == "__main__":
    raise SystemExit(main())
