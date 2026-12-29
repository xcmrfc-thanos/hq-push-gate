#!/usr/bin/env python3
"""Backfill deep 5m A-share K-line history via Baostock into ClickHouse ``kline_local``.

Progress is persisted as ISO dates (``YYYY-MM-DD``) under
``data/backfill-progress/baostock_5m.json`` for safe resumption.

Usage:
  python3 scripts/backfill/baostock_5m.py --codes sh.600000,sz.000001 --start 2011-01-01
Env:
  HQ_CLICKHOUSE_URL (default: http://localhost:23004)
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
import sys
import tempfile
import time
from collections.abc import Iterator
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.ck import ck_insert_body  # noqa: E402

SHANGHAI_TZ = ZoneInfo("Asia/Shanghai")
PROGRESS_FILE = _REPO_ROOT / "data" / "backfill-progress" / "baostock_5m.json"
FIELDS = "date,time,open,high,low,close,volume,amount"
SQL = (
    "INSERT INTO kline_local"
    " (event_id, ingest_version, market, symbol, period_min, begin_ts,"
    "  open, high, low, close, volume, amount) FORMAT JSONEachRow"
)


def load_progress() -> dict[str, dict[str, str]]:
    try:
        with PROGRESS_FILE.open(encoding="utf-8") as f:
            return json.load(f)  # type: ignore[no-any-return]
    except OSError:
        return {}


def save_progress(p: dict[str, dict[str, str]]) -> None:
    """Persist progress atomically via a same-directory temp file and ``os.replace``."""
    PROGRESS_FILE.parent.mkdir(parents=True, exist_ok=True)
    tmp_path: str | None = None
    try:
        with tempfile.NamedTemporaryFile(
            mode="w",
            encoding="utf-8",
            dir=PROGRESS_FILE.parent,
            prefix=f".{PROGRESS_FILE.name}.",
            suffix=".tmp",
            delete=False,
        ) as f:
            tmp_path = f.name
            json.dump(p, f, ensure_ascii=False, indent=1)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp_path, PROGRESS_FILE)
        tmp_path = None
    finally:
        if tmp_path is not None:
            try:
                os.unlink(tmp_path)
            except OSError:
                pass


def normalize_iso_date(raw: str | None) -> str | None:
    """Normalize ``YYYYMMDD`` or ``YYYY-MM-DD`` progress dates into ISO ``YYYY-MM-DD``."""
    if not raw:
        return None
    text = raw.strip()
    if len(text) == 8 and text.isdigit():
        return f"{text[:4]}-{text[4:6]}-{text[6:8]}"
    try:
        return dt.date.fromisoformat(text).isoformat()
    except ValueError:
        return None


def year_ranges(start: str, end: str) -> Iterator[tuple[str, str]]:
    """Split ``[start, end]`` into calendar-year segments."""
    d0, d1 = dt.date.fromisoformat(start), dt.date.fromisoformat(end)
    cur = d0
    while cur <= d1:
        seg_end = min(dt.date(cur.year, 12, 31), d1)
        yield cur.isoformat(), seg_end.isoformat()
        cur = dt.date(cur.year + 1, 1, 1)


def fetch_segment(bs_mod: Any, code: str, start: str, end: str) -> tuple[list[dict[str, Any]], str | None]:
    """Fetch a 5m unadjusted segment and return ``(bars, last_iso_date)``."""
    rs = bs_mod.query_history_k_data_plus(
        code,
        FIELDS,
        start_date=start,
        end_date=end,
        frequency="5",
        adjustflag="3",
    )
    bars: list[dict[str, Any]] = []
    last_date: str | None = None
    while rs.error_code == "0" and rs.next():
        row = rs.get_row_data()
        t = row[1]
        day, hm = t[:8], t[8:12]
        close_dt = dt.datetime.strptime(f"{day} {hm}", "%Y%m%d %H%M").replace(tzinfo=SHANGHAI_TZ)
        close_ts = int(close_dt.timestamp() * 1000)
        o, c, h, l_val = (float(x) if x else 0.0 for x in (row[2], row[5], row[3], row[4]))
        if o <= 0:
            continue
        bars.append(
            {
                "market": "A_SHARE",
                "symbol": code.split(".", 1)[1],
                "period_min": 5,
                "begin_ts": close_ts - 5 * 60_000,
                "open": o,
                "high": h,
                "low": l_val,
                "close": c,
                "volume": float(row[6] or 0),
                "amount": float(row[7] or 0),
            }
        )
        last_date = normalize_iso_date(day)
    return bars, last_date


def main() -> int:
    import baostock as bs

    ap = argparse.ArgumentParser(description="Backfill 5m A-share history from Baostock to ClickHouse.")
    ap.add_argument("--codes", required=True, help="Comma-separated codes, e.g. sh.600000,sz.000001")
    ap.add_argument("--start", default="2011-01-01")
    ap.add_argument("--end", default=dt.date.today().isoformat())
    ap.add_argument("--gap", type=float, default=1.0, help="Delay between segments in seconds")
    ap.add_argument("--ck", default=os.environ.get("HQ_CLICKHOUSE_URL", "http://localhost:23004"))
    args = ap.parse_args()

    progress = load_progress()
    lg = bs.login()
    if lg.error_code != "0":
        print(f"login failed: {lg.error_msg}", file=sys.stderr)
        return 1
    version = int(time.time() * 1_000_000)
    try:
        codes = [c.strip() for c in args.codes.split(",") if c.strip()]
        for code in codes:
            done_until = normalize_iso_date(progress.get(code, {}).get("done_until"))
            seg_start = max(args.start, done_until) if done_until else args.start
            total = 0
            for y0, y1 in year_ranges(seg_start, args.end):
                bars, last_date = fetch_segment(bs, code, y0, y1)
                if bars:
                    rows: list[str] = []
                    for b in bars:
                        item = dict(b)
                        item["event_id"] = (
                            f"{item['market']}:{item['symbol']}:{item['period_min']}:{item['begin_ts']}"
                        )
                        item["ingest_version"] = version
                        rows.append(json.dumps(item, separators=(",", ":")))
                    ck_insert_body(args.ck, SQL, "\n".join(rows) + "\n")
                    total += len(bars)
                if last_date:
                    progress[code] = {"done_until": last_date}
                    save_progress(progress)
                time.sleep(args.gap)
            print(f"{code}: +{total} bars (done_until={progress.get(code, {}).get('done_until')})")
    finally:
        bs.logout()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
