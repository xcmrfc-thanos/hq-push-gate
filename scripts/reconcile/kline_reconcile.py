#!/usr/bin/env python3
"""Daily multi-period K-line reconciliation: Eastmoney vs ClickHouse ``kline_local``.

Compares unadjusted (``fqt=0``) bars only across canonical periods (``1m,5m,15m,30m,60m,1d``)
and emits a JSON report with gap refill symbols.

Usage:
  python3 scripts/reconcile/kline_reconcile.py --symbols 600000,000001 --days 10
  python3 scripts/reconcile/kline_reconcile.py --symbols 600000 --days 5 --periods 1m,5m,1d --report-dir /tmp/reconcile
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

from scripts._lib.ck import ck_post_query  # noqa: E402
from scripts._lib.eastmoney import eastmoney_secid, external_get_json_multi  # noqa: E402

SHANGHAI_TZ = ZoneInfo("Asia/Shanghai")
ALLOWED_HOSTS = {"push2his.eastmoney.com", "push2delay.eastmoney.com"}
HOSTS = ["push2his.eastmoney.com", "push2delay.eastmoney.com"]
REPORT_DIR = Path(os.environ.get("HQ_RECONCILE_REPORT_DIR", "/tmp/reconcile"))
PRICE_TOL = 1e-6

DAILY_SQL = (
    "SELECT toStartOfDay(toDateTime(intDiv(begin_ts,1000),'Asia/Shanghai')) AS d,"
    " argMin(open, begin_ts) AS open, max(high) AS high, min(low) AS low,"
    " argMax(close, begin_ts) AS close"
    " FROM kline_local WHERE market='A_SHARE' AND symbol={sym:String}"
    " AND period_min=1 AND begin_ts >= {since_ms:Int64}"
    " GROUP BY d ORDER BY d DESC LIMIT {lim:UInt32} FORMAT JSON"
)

PERIOD_SQL = (
    "SELECT toDateTime(intDiv(begin_ts,1000),'Asia/Shanghai') AS t,"
    " argMin(open, begin_ts) AS open, max(high) AS high, min(low) AS low,"
    " argMax(close, begin_ts) AS close"
    " FROM kline_local WHERE market='A_SHARE' AND symbol={sym:String}"
    " AND period_min={pmin:UInt16} AND begin_ts >= {since_ms:Int64}"
    " GROUP BY t ORDER BY t DESC LIMIT {lim:UInt32} FORMAT JSON"
)

PERIOD_SPECS: dict[str, dict[str, int]] = {
    "1m": {"period_min": 1, "klt": 1, "seconds": 60, "bars_per_day": 240},
    "5m": {"period_min": 5, "klt": 5, "seconds": 300, "bars_per_day": 48},
    "15m": {"period_min": 15, "klt": 15, "seconds": 900, "bars_per_day": 16},
    "30m": {"period_min": 30, "klt": 30, "seconds": 1800, "bars_per_day": 8},
    "60m": {"period_min": 60, "klt": 60, "seconds": 3600, "bars_per_day": 4},
    "1d": {"period_min": 1440, "klt": 101, "seconds": 86400, "bars_per_day": 1},
}


def parse_periods(raw: str | None) -> list[str]:
    """Parse comma-separated canonical periods (defaults to ``['1d']``)."""
    text = (raw or "").strip()
    if not text:
        return ["1d"]
    periods: list[str] = []
    for part in text.split(","):
        token = part.strip().lower()
        if not token:
            continue
        if token not in PERIOD_SPECS:
            supported = ",".join(PERIOD_SPECS)
            raise ValueError(f"unsupported period {part.strip()!r}; supported: {supported}")
        if token not in periods:
            periods.append(token)
    if not periods:
        raise ValueError("no valid periods specified")
    return periods


def _source_limit(days: int, period: str) -> int:
    spec = PERIOD_SPECS[period]
    if period == "1d":
        return max(days, 1)
    return max(1, min(max(days, 1) * spec["bars_per_day"], 10000))


def _parse_time_ms(label: str, period: str) -> int:
    text = str(label)
    if period == "1d" or len(text) <= 10:
        fmt = "%Y-%m-%d"
    elif text.count(":") == 2:
        fmt = "%Y-%m-%d %H:%M:%S"
    else:
        fmt = "%Y-%m-%d %H:%M"
    parsed = dt.datetime.strptime(text, fmt).replace(tzinfo=SHANGHAI_TZ)
    return int(parsed.timestamp() * 1000)


def _lookback_since_ms(days: int) -> int:
    today = dt.datetime.now(SHANGHAI_TZ).date()
    start_day = today - dt.timedelta(days=max(days * 2, 20))
    return int(dt.datetime(start_day.year, start_day.month, start_day.day, tzinfo=SHANGHAI_TZ).timestamp() * 1000)


def fetch_source_period(symbol: str, days: int, period: str = "1d", fqt: int = 0) -> dict[int, dict[str, float]]:
    """Fetch Eastmoney K-lines for ``period`` and return ``{ts_ms: ohlc}``."""
    if period not in PERIOD_SPECS:
        raise ValueError(f"unsupported period: {period}")
    spec = PERIOD_SPECS[period]
    qs = urllib.parse.urlencode(
        {
            "secid": eastmoney_secid(symbol),
            "klt": spec["klt"],
            "fqt": fqt,
            "lmt": str(_source_limit(days, period)),
            "end": "20500101",
            "fields1": "f1,f2,f3",
            "fields2": "f51,f52,f53,f54,f55,f56,f57",
        }
    )
    urls = [f"https://{h}/api/qt/stock/kline/get?{qs}" for h in HOSTS]
    data = external_get_json_multi(urls, ALLOWED_HOSTS).get("data") or {}
    out: dict[int, dict[str, float]] = {}
    for row in data.get("klines") or []:
        p = row.split(",")
        key = _parse_time_ms(p[0], period)
        out[key] = {
            "open": float(p[1]),
            "high": float(p[3]),
            "low": float(p[4]),
            "close": float(p[2]),
        }
    return out


def fetch_source_daily(symbol: str, days: int, fqt: int) -> dict[int, dict[str, float]]:
    """Fetch daily Eastmoney K-lines (convenience wrapper)."""
    return fetch_source_period(symbol, days, "1d", fqt=fqt)


def ck_period(
    base_url: str,
    symbol: str,
    days: int,
    period: str = "1d",
    *,
    allow_cluster: bool | None = None,
) -> dict[int, dict[str, float]]:
    """Query ClickHouse K-lines for ``period`` via POST multipart/form-data."""
    if period not in PERIOD_SPECS:
        raise ValueError(f"unsupported period: {period}")
    since_ms = str(_lookback_since_ms(days))
    if period == "1d":
        sql = DAILY_SQL
        params = {"sym": symbol, "lim": str(days), "since_ms": since_ms}
        col = "d"
    else:
        spec = PERIOD_SPECS[period]
        sql = PERIOD_SQL
        params = {
            "sym": symbol,
            "pmin": str(spec["period_min"]),
            "lim": str(_source_limit(days, period)),
            "since_ms": since_ms,
        }
        col = "t"
    resp = ck_post_query(base_url, sql, params, allow_cluster=allow_cluster)
    rows = resp.get("data", []) if isinstance(resp, dict) else resp
    out: dict[int, dict[str, float]] = {}
    for r in rows:
        key = _parse_time_ms(str(r.get(col, "")), period)
        out[key] = {
            "open": float(r["open"]),
            "high": float(r["high"]),
            "low": float(r["low"]),
            "close": float(r["close"]),
        }
    return out


def _format_bar_key(key_ms: int, period: str) -> str:
    fmt = "%Y-%m-%d" if period == "1d" else "%Y-%m-%d %H:%M:%S"
    return dt.datetime.fromtimestamp(key_ms / 1000, tz=SHANGHAI_TZ).strftime(fmt)


def compare(
    symbol: str,
    src: dict[int, dict[str, float]],
    dst: dict[int, dict[str, float]],
    period: str = "1d",
) -> list[dict[str, Any]]:
    """Compare source and ClickHouse OHLC bars within relative tolerance ``PRICE_TOL``."""
    issues: list[dict[str, Any]] = []
    for day, sb in sorted(src.items()):
        db = dst.get(day)
        day_str = _format_bar_key(day, period)
        if db is None:
            issues.append(
                {
                    "symbol": symbol,
                    "period": period,
                    "day": day_str,
                    "type": "missing_in_ck",
                    "basis": "raw",
                }
            )
            continue
        for k in ("open", "high", "low", "close"):
            if abs(sb[k] - db[k]) > PRICE_TOL * max(1.0, abs(sb[k])):
                issues.append(
                    {
                        "symbol": symbol,
                        "period": period,
                        "day": day_str,
                        "type": f"mismatch_{k}",
                        "basis": "raw",
                        "source": sb[k],
                        "ck": db[k],
                    }
                )
    return issues


def _period_summary(
    period: str,
    symbols: list[str],
    checked: int,
    period_issues: list[dict[str, Any]],
) -> dict[str, Any]:
    missing = sum(1 for x in period_issues if x["type"] == "missing_in_ck")
    mismatches = sum(1 for x in period_issues if str(x["type"]).startswith("mismatch_"))
    return {
        "period": period,
        "period_min": PERIOD_SPECS[period]["period_min"],
        "symbols": len(symbols),
        "checked_bars": checked,
        "issues": len(period_issues),
        "missing_in_ck": missing,
        "mismatches": mismatches,
        "status": "ok" if not period_issues else "diff",
    }


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Reconcile Eastmoney K-lines against ClickHouse kline_local.")
    ap.add_argument("--symbols", required=True, help="Comma-separated A-share symbols")
    ap.add_argument("--days", type=int, default=10, help="Lookback trading days")
    ap.add_argument("--ck", default=os.environ.get("HQ_CLICKHOUSE_URL", "http://localhost:23004"))
    ap.add_argument("--periods", default="1d", help="Comma-separated periods: 1m,5m,15m,30m,60m,1d")
    ap.add_argument("--report-dir", type=Path, default=REPORT_DIR, help="Output directory for JSON report")
    ap.add_argument("--allow-cluster", action="store_true", help="Allow non-loopback ClickHouse host")
    args = ap.parse_args(argv)
    try:
        periods = parse_periods(args.periods)
    except ValueError as exc:
        ap.error(str(exc))

    allow_cluster = True if args.allow_cluster else None
    issues: list[dict[str, Any]] = []
    advisory: list[dict[str, Any]] = []
    period_issues_map: dict[str, list[dict[str, Any]]] = {p: [] for p in periods}
    checked_map: dict[str, int] = {p: 0 for p in periods}
    symbols = [s.strip() for s in args.symbols.split(",") if s.strip()]

    for pi, period in enumerate(periods):
        for si, sym in enumerate(symbols):
            src_raw = fetch_source_period(sym, args.days, period, fqt=0)
            dst_raw = (
                ck_period(args.ck, sym, args.days, period, allow_cluster=allow_cluster)
                if allow_cluster is not None
                else ck_period(args.ck, sym, args.days, period)
            )
            checked_map[period] += len(src_raw)
            found = compare(sym, src_raw, dst_raw, period=period)
            period_issues_map[period].extend(found)
            issues.extend(found)

            if period == "1d" and not dst_raw:
                src_fq = fetch_source_daily(sym, args.days, fqt=1)
                if src_fq:
                    advisory.append({"symbol": sym, "basis": "fq1", "note": "no ck coverage"})
            if si < len(symbols) - 1 or pi < len(periods) - 1:
                time.sleep(0.8)

    refill = sorted({str(x["symbol"]) for x in issues if x["type"] == "missing_in_ck"})
    period_summaries = {p: _period_summary(p, symbols, checked_map[p], period_issues_map[p]) for p in periods}
    now_sh = dt.datetime.now(SHANGHAI_TZ)
    report = {
        "generated_at": now_sh.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "lookback_days": args.days,
        "periods": periods,
        "symbols": symbols,
        "issues": issues,
        "advisory": advisory,
        "refill": refill,
        "period_summaries": period_summaries,
        "summary": {
            "periods": period_summaries,
            "total_issues": len(issues),
            "advisory": len(advisory),
            "refill_symbols": len(refill),
        },
    }
    report_dir: Path = args.report_dir
    report_dir.mkdir(parents=True, exist_ok=True)
    out = report_dir / f"report-{now_sh.strftime('%Y%m%d-%H%M%S')}.json"
    out.write_text(json.dumps(report, ensure_ascii=False, indent=1), encoding="utf-8")
    print(f"issues={len(issues)} advisory={len(advisory)} refill={len(refill)}")
    print(f"report: {out}")
    print("summary: " + json.dumps(report["summary"], ensure_ascii=False))
    return 1 if issues else 0


if __name__ == "__main__":
    raise SystemExit(main())
