#!/usr/bin/env python3
"""Backfill recent 1m A-share K-lines from Eastmoney into ClickHouse ``kline_local``.

Usage:
  python3 scripts/backfill/eastmoney_1m.py --symbols 600000,000001 --days 5
Env:
  HQ_CLICKHOUSE_URL (default: http://localhost:23004)
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import sys
import time
import urllib.parse
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.ck import ClickHouseSecurityError, ck_insert_body  # noqa: E402
from scripts._lib.eastmoney import (  # noqa: E402
    SecurityError,
    eastmoney_secid,
    external_get_json_multi,
)

SHANGHAI_TZ = ZoneInfo("Asia/Shanghai")
ALLOWED_HOSTS = {"push2his.eastmoney.com", "push2delay.eastmoney.com"}
HOSTS = ["push2his.eastmoney.com", "push2delay.eastmoney.com"]
FIELDS = "f51,f52,f53,f54,f55,f56,f57"


def fetch_klines(symbol: str, days: int) -> list[dict[str, Any]]:
    """Fetch 1m unadjusted (``fqt=0``) K-lines from Eastmoney."""
    qs = urllib.parse.urlencode(
        {
            "secid": eastmoney_secid(symbol),
            "klt": 1,
            "fqt": 0,
            "lmt": str(days * 240),
            "end": "20500101",
            "fields1": "f1,f2,f3",
            "fields2": FIELDS,
        }
    )
    urls = [f"https://{h}/api/qt/stock/kline/get?{qs}" for h in HOSTS]
    data = external_get_json_multi(urls, ALLOWED_HOSTS).get("data") or {}
    bars: list[dict[str, Any]] = []
    for row in data.get("klines") or []:
        p = row.split(",")
        close_dt = dt.datetime.strptime(p[0], "%Y-%m-%d %H:%M").replace(tzinfo=SHANGHAI_TZ)
        close_ts = int(close_dt.timestamp() * 1000)
        bars.append(
            {
                "market": "A_SHARE",
                "symbol": symbol,
                "period_min": 1,
                "begin_ts": close_ts - 60_000,
                "open": float(p[1]),
                "close": float(p[2]),
                "high": float(p[3]),
                "low": float(p[4]),
                "volume": float(p[5]) * 100,
                "amount": float(p[6]),
            }
        )
    return bars


def insert_ck(base_url: str, bars: list[dict[str, Any]], version: int) -> None:
    """Write normalized 1m bars into ClickHouse ``kline_local``."""
    if not bars:
        return
    sql = (
        "INSERT INTO kline_local"
        " (event_id, ingest_version, market, symbol, period_min, begin_ts,"
        "  open, high, low, close, volume, amount) FORMAT JSONEachRow"
    )
    rows: list[str] = []
    for b in bars:
        item = dict(b)
        item["event_id"] = f"{item['market']}:{item['symbol']}:{item['period_min']}:{item['begin_ts']}"
        item["ingest_version"] = version
        rows.append(json.dumps(item, separators=(",", ":")))
    ck_insert_body(base_url, sql, "\n".join(rows) + "\n")


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Backfill recent 1m K-lines from Eastmoney to ClickHouse.")
    ap.add_argument("--symbols", required=True, help="Comma-separated A-share symbols")
    ap.add_argument("--days", type=int, default=5, help="Lookback trading days (max ~5)")
    ap.add_argument("--gap", type=float, default=0.8, help="Delay between requests in seconds")
    ap.add_argument("--ck", default=os.environ.get("HQ_CLICKHOUSE_URL", "http://localhost:23004"))
    args = ap.parse_args(argv)

    version = int(time.time() * 1_000_000)
    symbols = [s.strip() for s in args.symbols.split(",") if s.strip()]
    succeeded = 0
    for i, sym in enumerate(symbols):
        try:
            bars = fetch_klines(sym, args.days)
            insert_ck(args.ck, bars, version)
            print(f"{sym}: {len(bars)} bars -> CK")
            succeeded += 1
        except (SecurityError, ClickHouseSecurityError, Exception) as exc:  # noqa: BLE001
            print(f"{sym}: FAILED {exc}")
        if i < len(symbols) - 1:
            time.sleep(args.gap)
    if symbols and succeeded == 0:
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
