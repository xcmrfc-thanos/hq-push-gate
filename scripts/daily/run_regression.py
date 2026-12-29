#!/usr/bin/env python3
"""NL2Condition regression runner executing ``scripts/daily/regression_set.json`` against a live LLM.

Usage:
  HQ_MASTER_KEYS=... python3 scripts/daily/run_regression.py [--channel-env] [--verbose]
Exit code: 0 if acceptance rate >= ``LLM_MIN_ACCEPT`` (default 0.85), else 1.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
from pathlib import Path
from typing import Any

import httpx

_REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(_REPO_ROOT / "services" / "ai-query"))

from app.application.nl2cond import SYSTEM_PROMPT, UnknownCondition  # noqa: E402
from app.domain.condition import UnknownResult, parse_condition, to_json  # noqa: E402
from app.infrastructure.llm_gateway import (  # noqa: E402
    CircuitBreakerState,
    DailyQuotaLimiter,
    GatewayConfig,
    LLMGateway,
)
from app.infrastructure.llm_repo import ChannelRepo  # noqa: E402
from app.infrastructure.secrets import load_keys  # noqa: E402

MIN_ACCEPT = float(os.environ.get("LLM_MIN_ACCEPT", "0.85"))


async def _open_channels(use_env: bool) -> tuple[ChannelRepo, Any]:
    if use_env:
        return ChannelRepo(pool=None, env=os.environ), None
    from app.main import _pg_conninfo
    from psycopg_pool import AsyncConnectionPool

    conninfo = _pg_conninfo()
    if not conninfo:
        return ChannelRepo(pool=None), None
    pool = AsyncConnectionPool(
        conninfo=conninfo, min_size=1, max_size=2, kwargs={"autocommit": True}, open=False
    )
    await pool.open(wait=True, timeout=5.0)
    return ChannelRepo(pool), pool


def evaluate_case_output(raw_text: str) -> dict[str, Any] | None:
    """Parse LLM output into a canonical condition dict, returning ``None`` for ``UnknownResult``."""
    try:
        cond = parse_condition(raw_text)
    except (UnknownCondition, ValueError):
        return None
    if isinstance(cond, UnknownResult):
        return None
    return json.loads(to_json(cond))  # type: ignore[no-any-return]


async def run(use_env: bool, verbose: bool) -> tuple[list[dict[str, Any]], float]:
    data_path = _REPO_ROOT / "scripts" / "daily" / "regression_set.json"
    cases = json.loads(data_path.read_text(encoding="utf-8"))

    repo, pool = await _open_channels(use_env)
    http = httpx.AsyncClient(timeout=30.0)
    gw = LLMGateway(
        repo,
        http,
        CircuitBreakerState(None),
        DailyQuotaLimiter(None, 0, 0),
        GatewayConfig(max_attempts=3),
    )
    results: list[dict[str, Any]] = []
    try:
        for c in cases:
            q = c["question"]
            try:
                text, _channel = await gw.complete(SYSTEM_PROMPT, q)
                got = evaluate_case_output(text)
            except Exception as exc:  # noqa: BLE001 record upstream error and continue
                results.append({"question": q, "error": str(exc)})
                continue
            exp = c.get("expected")
            ok = got == exp
            results.append({"question": q, "expected": exp, "got": got, "ok": ok})
            if verbose:
                print(("PASS" if ok else "FAIL"), q, "->", got)
    finally:
        await http.aclose()
        if pool is not None:
            await pool.close()
    passed = sum(1 for r in results if r.get("ok"))
    rate = passed / len(results) if results else 0.0
    return results, rate


def main() -> int:
    ap = argparse.ArgumentParser(description="Run NL2Condition regression suite.")
    ap.add_argument("--channel-env", action="store_true", help="Use LLM_* env fallback channel")
    ap.add_argument("--verbose", action="store_true")
    args = ap.parse_args()

    if not args.channel_env:
        load_keys()
    results, rate = asyncio.run(run(args.channel_env, args.verbose))

    print("\n== NL2Condition regression summary ==")
    for r in results:
        if r.get("error"):
            print("ERROR", r["question"], r["error"])
        elif not r["ok"]:
            print("FAIL", r["question"], "expected", r["expected"], "got", r["got"])
    passed = sum(1 for r in results if r.get("ok"))
    print(f"pass_rate={rate:.0%} ({passed}/{len(results)}, threshold={MIN_ACCEPT:.0%})")
    return 0 if rate >= MIN_ACCEPT else 1


if __name__ == "__main__":
    raise SystemExit(main())
