#!/usr/bin/env python3
"""Sync A-share symbol metadata and fundamentals from Eastmoney into PostgreSQL ``symbol_meta``.

Usage:
  python3 scripts/backfill/sync_symbol_meta.py
Env:
  HQ_PG_HOST/PORT/USER/PASSWORD/DB (or PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE)
"""
from __future__ import annotations

import argparse
import datetime as dt
import math
import sys
import time
import urllib.parse
from pathlib import Path
from typing import Any

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.eastmoney import external_get_json_multi  # noqa: E402
from scripts._lib.pg import pg_connect  # noqa: E402

ALLOWED_HOSTS = {"push2.eastmoney.com", "push2delay.eastmoney.com"}
HOSTS = ["push2.eastmoney.com", "push2delay.eastmoney.com"]
FS = "m:0+t:6,m:0+t:80,m:1+t:2,m:1+t:23,m:0+t:81+s:2048"

UPSERT = """
INSERT INTO symbol_meta (
  market, symbol, name, board, list_date, status,
  is_st, market_board, industry, market_cap, float_cap,
  pe_ttm, pb, turnover_rate, volume_ratio,
  concepts, main_net_inflow, main_inflow_pct, roe
)
VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
ON CONFLICT (market, symbol) DO UPDATE SET
  name = EXCLUDED.name,
  board = EXCLUDED.board,
  list_date = EXCLUDED.list_date,
  status = EXCLUDED.status,
  is_st = EXCLUDED.is_st,
  market_board = EXCLUDED.market_board,
  industry = EXCLUDED.industry,
  market_cap = EXCLUDED.market_cap,
  float_cap = EXCLUDED.float_cap,
  pe_ttm = EXCLUDED.pe_ttm,
  pb = EXCLUDED.pb,
  turnover_rate = EXCLUDED.turnover_rate,
  volume_ratio = EXCLUDED.volume_ratio,
  concepts = EXCLUDED.concepts,
  main_net_inflow = EXCLUDED.main_net_inflow,
  main_inflow_pct = EXCLUDED.main_inflow_pct,
  roe = EXCLUDED.roe
"""


def derive_market_board(code: str) -> str:
    """Map an A-share ticker prefix to its listing board."""
    if code.startswith(("688", "689")):
        return "STAR"
    if code.startswith(("300", "301")):
        return "CHINEXT"
    if code.startswith(("43", "83", "87", "92")):
        return "BSE"
    return "MAIN"


def derive_is_st(name: str) -> bool:
    """Return True when the security name marks ST or delisting status."""
    upper = (name or "").upper()
    return "ST" in upper or "退" in name


def parse_list_date(raw: Any) -> str | None:
    """Parse Eastmoney ``f26`` listing date encoded as ``YYYYMMDD``."""
    if isinstance(raw, bool) or raw is None:
        return None
    text = str(int(raw)) if isinstance(raw, (int, float)) and math.isfinite(raw) else str(raw).strip()
    if len(text) != 8 or not text.isdigit():
        return None
    try:
        parsed = dt.date(int(text[:4]), int(text[4:6]), int(text[6:8]))
    except ValueError:
        return None
    return parsed.isoformat() if parsed.year >= 1990 else None


def num_or_none(v: Any) -> float | None:
    """Return a finite float value, rejecting booleans, NaN, and infinities."""
    if isinstance(v, bool) or not isinstance(v, (int, float)):
        return None
    val = float(v)
    return val if math.isfinite(val) else None


def fetch_page(page: int, size: int) -> dict[str, Any]:
    qs = urllib.parse.urlencode(
        {
            "pn": page,
            "pz": size,
            "po": 1,
            "np": 1,
            "fltt": 2,
            "inav": 1,
            "fid": "f12",
            "fs": FS,
            "fields": "f8,f9,f10,f12,f13,f14,f20,f21,f23,f26,f37,f62,f100,f103,f184",
        }
    )
    urls = [f"https://{h}/api/qt/clist/get?{qs}" for h in HOSTS]
    return external_get_json_multi(urls, ALLOWED_HOSTS)


def main() -> None:
    ap = argparse.ArgumentParser(description="Sync A-share metadata into PostgreSQL symbol_meta.")
    ap.add_argument("--page-size", type=int, default=200)
    ap.add_argument("--gap", type=float, default=0.5)
    args = ap.parse_args()

    conn = pg_connect()
    total, page = 0, 1
    try:
        with conn.cursor() as cur:
            while True:
                data = fetch_page(page, args.page_size).get("data") or {}
                diff = data.get("diff") or []
                if not diff:
                    break
                for d in diff:
                    code = str(d.get("f12", ""))
                    if len(code) != 6:
                        continue
                    name = str(d.get("f14", ""))
                    industry = d.get("f100") or None
                    concepts_raw = d.get("f103")
                    concepts = (
                        str(concepts_raw).strip()
                        if isinstance(concepts_raw, str) and concepts_raw.strip()
                        else None
                    )
                    list_date = parse_list_date(d.get("f26"))
                    cur.execute(
                        UPSERT,
                        (
                            "A_SHARE",
                            code,
                            name,
                            industry,
                            list_date,
                            1,
                            derive_is_st(name),
                            derive_market_board(code),
                            industry,
                            num_or_none(d.get("f20")),
                            num_or_none(d.get("f21")),
                            num_or_none(d.get("f9")),
                            num_or_none(d.get("f23")),
                            num_or_none(d.get("f8")),
                            num_or_none(d.get("f10")),
                            concepts,
                            num_or_none(d.get("f62")),
                            num_or_none(d.get("f184")),
                            num_or_none(d.get("f37")),
                        ),
                    )
                conn.commit()
                total += len(diff)
                got = data.get("total") or 0
                if page * args.page_size >= got:
                    break
                page += 1
                time.sleep(args.gap)
        print(f"symbol_meta upserted: {total}")
    finally:
        conn.close()


if __name__ == "__main__":
    main()
