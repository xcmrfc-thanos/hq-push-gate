#!/usr/bin/env python3
"""Compute end-of-day technical indicators from ``stock_daily`` into ``stock_daily_indicator``.

Usage:
  python3 scripts/daily/compute_daily_indicators.py --market A_SHARE --days 5
  python3 scripts/daily/compute_daily_indicators.py --symbols 600519,000001 --dry-run
  python3 scripts/daily/compute_daily_indicators.py --rollup-kline --days 3

Env:
  HQ_CLICKHOUSE_URL (default: http://127.0.0.1:23004)
  HQ_CLICKHOUSE_USER (default: hqpush)
  HQ_CLICKHOUSE_PASSWORD (default: hqpush)
"""
from __future__ import annotations

import argparse
import datetime
import json
import os
import sys
import time
from pathlib import Path
from typing import Any

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.ck import ck_insert_body, ck_post_query  # noqa: E402

DEFAULT_LOOKBACK_CALENDAR_DAYS = 200
MIN_BARS_FOR_FULL_INDICATORS = 60


def _ema_series(values: list[float], period: int) -> list[float]:
    if not values:
        return []
    k = 2.0 / (period + 1.0)
    out = [values[0]]
    for v in values[1:]:
        out.append(out[-1] * (1.0 - k) + v * k)
    return out


def _rsi14_series(closes: list[float], period: int = 14) -> list[float]:
    n = len(closes)
    out = [0.0] * n
    if n <= period:
        return out
    gains = [max(closes[i] - closes[i - 1], 0.0) for i in range(1, period + 1)]
    losses = [max(closes[i - 1] - closes[i], 0.0) for i in range(1, period + 1)]
    avg_gain = sum(gains) / period
    avg_loss = sum(losses) / period

    def _to_rsi(g: float, loss: float) -> float:
        if loss == 0.0:
            return 100.0 if g > 0.0 else 50.0
        return round(100.0 - 100.0 / (1.0 + g / loss), 2)

    out[period] = _to_rsi(avg_gain, avg_loss)
    for i in range(period + 1, n):
        delta = closes[i] - closes[i - 1]
        avg_gain = (avg_gain * (period - 1) + max(delta, 0.0)) / period
        avg_loss = (avg_loss * (period - 1) + max(-delta, 0.0)) / period
        out[i] = _to_rsi(avg_gain, avg_loss)
    return out


def compute_indicators_for_symbol(
    market: str,
    symbol: str,
    bars: list[dict[str, Any]],
    emit_last_n: int = 1,
    ingest_version: int | None = None,
) -> list[dict[str, Any]]:
    """Compute indicator rows for ascending daily bars of a single symbol."""
    if not bars:
        return []
    ordered = sorted(bars, key=lambda b: str(b["date"]))
    n = len(ordered)
    closes = [float(b["close"]) for b in ordered]
    highs = [float(b["high"]) for b in ordered]
    volumes = [float(b["volume"]) for b in ordered]
    pcts = [float(b.get("pct_chg") or 0.0) for b in ordered]

    ema12 = _ema_series(closes, 12)
    ema26 = _ema_series(closes, 26)
    dif = [a - b for a, b in zip(ema12, ema26, strict=True)]
    dea = _ema_series(dif, 9)
    rsi14 = _rsi14_series(closes, 14)

    consec_up = [0] * n
    consec_down = [0] * n
    for i in range(n):
        p = pcts[i]
        if p == 0.0 and i > 0:
            p = closes[i] - closes[i - 1]
        if p > 0.0:
            consec_up[i] = (consec_up[i - 1] + 1) if i > 0 else 1
            consec_down[i] = 0
        elif p < 0.0:
            consec_down[i] = (consec_down[i - 1] + 1) if i > 0 else 1
            consec_up[i] = 0

    ver = ingest_version if ingest_version is not None else int(time.time() * 1000)
    start_idx = max(0, n - max(emit_last_n, 1))
    rows: list[dict[str, Any]] = []

    for i in range(start_idx, n):
        c = closes[i]

        def _sma(win: int, idx: int = i) -> float:
            if idx + 1 < win:
                return 0.0
            return round(sum(closes[idx + 1 - win : idx + 1]) / win, 4)

        ma5 = _sma(5)
        ma10 = _sma(10)
        ma20 = _sma(20)
        ma60 = _sma(60)
        ma_bull = 1 if (i + 1 >= 20 and ma5 > ma10 > ma20 and c >= ma5) else 0

        macd_cross = 0
        if i + 1 >= 26:
            if dif[i - 1] <= dea[i - 1] and dif[i] > dea[i]:
                macd_cross = 1
            elif dif[i - 1] >= dea[i - 1] and dif[i] < dea[i]:
                macd_cross = -1

        vol_ratio_5d = 0.0
        if i >= 5:
            avg5 = sum(volumes[i - 5 : i]) / 5.0
            if avg5 > 0.0:
                vol_ratio_5d = round(volumes[i] / avg5, 2)

        high_20d = round(max(highs[max(0, i - 19) : i + 1]), 4)
        high_60d = round(max(highs[max(0, i - 59) : i + 1]), 4)
        prev19_close_max = max(closes[i - 19 : i]) if i >= 19 else float("inf")
        prev59_close_max = max(closes[i - 59 : i]) if i >= 59 else float("inf")
        is_new_high_20d = 1 if (i >= 19 and c >= prev19_close_max and highs[i] >= high_20d) else 0
        is_new_high_60d = 1 if (i >= 59 and c >= prev59_close_max and highs[i] >= high_60d) else 0

        rows.append(
            {
                "market": market,
                "symbol": symbol,
                "date": str(ordered[i]["date"]),
                "close": round(c, 4),
                "pct_chg": round(pcts[i], 4),
                "volume": round(volumes[i], 2),
                "amount": round(float(ordered[i].get("amount", 0.0)), 2),
                "ma5": ma5,
                "ma10": ma10,
                "ma20": ma20,
                "ma60": ma60,
                "ma_bull": ma_bull,
                "macd_dif": round(dif[i], 4),
                "macd_dea": round(dea[i], 4),
                "macd_hist": round((dif[i] - dea[i]) * 2.0, 4),
                "macd_cross": macd_cross,
                "rsi14": rsi14[i],
                "vol_ratio_5d": vol_ratio_5d,
                "high_20d": high_20d,
                "high_60d": high_60d,
                "is_new_high_20d": is_new_high_20d,
                "is_new_high_60d": is_new_high_60d,
                "consec_up_days": consec_up[i],
                "consec_down_days": consec_down[i],
                "ingest_version": ver,
            }
        )
    return rows


class CHClient:
    """ClickHouse HTTP client using POST queries and header-based Basic Auth."""

    def __init__(self, url: str, user: str, password: str, allow_cluster: bool | None = None) -> None:
        self.url = url.rstrip("/")
        self.user = user
        self.password = password
        self.allow_cluster = allow_cluster

    def query_json(self, sql: str, params: dict[str, str]) -> list[dict[str, Any]]:
        data = ck_post_query(
            self.url,
            sql,
            params,
            user=self.user,
            password=self.password,
            allow_cluster=self.allow_cluster,
        )
        rows = data.get("data", [])
        return list(rows) if isinstance(rows, list) else []

    def execute(self, sql: str, body: bytes | None = None, params: dict[str, str] | None = None) -> None:
        ck_insert_body(
            self.url,
            sql,
            body if body is not None else b"",
            params=params,
            user=self.user,
            password=self.password,
            allow_cluster=self.allow_cluster,
        )


def rollup_kline_to_daily(ch: CHClient, market: str, since_date: str) -> None:
    """Roll up 1m bars into ``stock_daily`` using the prior trading day's close as ``pre_close``."""
    ver = str(int(time.time() * 1000))
    sql = """
INSERT INTO stock_daily (
  market, symbol, date, open, high, low, close, pre_close, pct_chg, volume, amount, ingest_version
)
SELECT
  market,
  symbol,
  date,
  open,
  high,
  low,
  close,
  if(prev_close > 0, prev_close, open) AS pre_close,
  if(if(prev_close > 0, prev_close, open) > 0,
     (close - if(prev_close > 0, prev_close, open)) / if(prev_close > 0, prev_close, open) * 100.0,
     0.0) AS pct_chg,
  volume,
  amount,
  {ver:UInt64} AS ingest_version
FROM (
  SELECT
    market,
    symbol,
    date,
    open,
    high,
    low,
    close,
    lagInFrame(close) OVER (PARTITION BY market, symbol ORDER BY date) AS prev_close,
    volume,
    amount
  FROM (
    SELECT
      market,
      symbol,
      toDate(toDateTime(intDiv(begin_ts, 1000), 'Asia/Shanghai')) AS date,
      argMin(open, begin_ts) AS open,
      max(high) AS high,
      min(low) AS low,
      argMax(close, begin_ts) AS close,
      sum(volume) AS volume,
      sum(amount) AS amount
    FROM kline_local
    WHERE market = {mkt:String} AND period_min = 1
      AND toDate(toDateTime(intDiv(begin_ts, 1000), 'Asia/Shanghai')) >= {d0:Date} - 7
    GROUP BY market, symbol, date
  )
)
WHERE date >= {d0:Date}
"""
    ch.execute(sql, params={"mkt": market, "d0": since_date, "ver": ver})


def detect_missing(
    requested_symbols: list[str],
    by_symbol: dict[str, list[dict[str, Any]]],
    min_bars: int = MIN_BARS_FOR_FULL_INDICATORS,
) -> dict[str, Any]:
    """Identify missing symbols, short histories, and incomplete bars."""
    missing_symbols: list[str] = []
    insufficient: list[dict[str, Any]] = []
    warnings: list[dict[str, Any]] = []

    for sym in requested_symbols:
        if not by_symbol.get(sym):
            missing_symbols.append(sym)
            warnings.append(
                {
                    "type": "missing_symbol",
                    "symbol": sym,
                    "message": "no stock_daily rows in requested window",
                }
            )
    for sym, bars in sorted(by_symbol.items()):
        if not bars:
            if sym not in missing_symbols:
                missing_symbols.append(sym)
                warnings.append({"type": "missing_symbol", "symbol": sym, "message": "empty bar series"})
            continue
        if len(bars) < min_bars:
            item = {"symbol": sym, "bars": len(bars), "required": min_bars}
            insufficient.append(item)
            warnings.append(
                {
                    "type": "insufficient_history",
                    **item,
                    "message": "insufficient bars for full MA60/MACD window",
                }
            )
        for bar in bars:
            missing_fields = [
                k for k in ("date", "open", "high", "low", "close", "volume") if bar.get(k) is None
            ]
            if missing_fields:
                warnings.append(
                    {
                        "type": "missing_fields",
                        "symbol": sym,
                        "date": str(bar.get("date")),
                        "fields": missing_fields,
                    }
                )
                break
    if not by_symbol:
        warnings.append({"type": "no_data", "message": "no symbols covered in requested window"})
    return {
        "missing_symbols": missing_symbols,
        "insufficient_history": insufficient,
        "warnings": warnings,
    }


def build_indicator_summary(
    *,
    market: str,
    days: int,
    dry_run: bool,
    symbols_requested: list[str],
    symbols_covered: int,
    rows_computed: int,
    rows_written: int,
    elapsed_ms: int,
    compute_elapsed_ms: int,
    missing: dict[str, Any] | None = None,
    rollup_since: str | None = None,
    samples: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Build a canonical structured JSON summary without duplicate keys."""
    missing_info = missing or {"missing_symbols": [], "insufficient_history": [], "warnings": []}
    warnings = list(missing_info.get("warnings", []))
    summary: dict[str, Any] = {
        "event": "daily_indicators_summary",
        "level": "WARN" if warnings else "INFO",
        "market": market,
        "days": days,
        "dry_run": bool(dry_run),
        "symbols_requested": len(symbols_requested),
        "symbols_covered": symbols_covered,
        "rows_computed": rows_computed,
        "rows_written": rows_written,
        "elapsed_ms": elapsed_ms,
        "compute_elapsed_ms": compute_elapsed_ms,
        "missing_symbols": missing_info.get("missing_symbols", []),
        "insufficient_history": missing_info.get("insufficient_history", []),
        "warning_count": len(warnings),
        "warnings": warnings,
    }
    if rollup_since:
        summary["rollup_since"] = rollup_since
    if dry_run and samples:
        summary["samples"] = samples
    return summary


def main() -> int:
    ap = argparse.ArgumentParser(description="Compute daily technical indicators into stock_daily_indicator.")
    ap.add_argument("--market", default="A_SHARE")
    ap.add_argument("--symbols", default="", help="Comma-separated symbols (empty = full market)")
    ap.add_argument("--days", type=int, default=1, help="Recompute latest N trading days")
    ap.add_argument("--lookback", type=int, default=DEFAULT_LOOKBACK_CALENDAR_DAYS, help="Calendar-day window")
    ap.add_argument("--rollup-kline", action="store_true", help="Roll up 1m kline_local into stock_daily first")
    ap.add_argument("--allow-cluster", action="store_true", help="Allow non-loopback ClickHouse host")
    ap.add_argument("--batch-size", type=int, default=1000)
    ap.add_argument("--dry-run", action="store_true", help="Compute and print samples without writing")
    args = ap.parse_args()

    started = time.monotonic()
    rollup_since: str | None = None
    ch = CHClient(
        url=os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004"),
        user=os.environ.get("HQ_CLICKHOUSE_USER", "hqpush"),
        password=os.environ.get("HQ_CLICKHOUSE_PASSWORD", ""),
        allow_cluster=True if args.allow_cluster else None,
    )
    d1 = datetime.date.today().isoformat()
    d0 = (datetime.date.today() - datetime.timedelta(days=max(args.lookback, 90))).isoformat()

    if args.rollup_kline and not args.dry_run:
        rollup_since = (datetime.date.today() - datetime.timedelta(days=max(args.days * 2, 7))).isoformat()
        rollup_kline_to_daily(ch, args.market, rollup_since)

    params: dict[str, str] = {"mkt": args.market, "d0": d0, "d1": d1}
    sym_filter = ""
    requested_symbols: list[str] = []
    if args.symbols.strip():
        syms = [s.strip() for s in args.symbols.split(",") if s.strip()]
        requested_symbols = [s for s in syms if s.replace(".", "").replace("-", "").isalnum()]
        params["syms"] = "[" + ",".join(f"'{s}'" for s in requested_symbols) + "]"
        sym_filter = " AND symbol IN {syms:Array(String)}"

    sql = (
        "SELECT symbol, toString(date) AS date, "
        "argMax(open, ingest_version) AS open, argMax(high, ingest_version) AS high, "
        "argMax(low, ingest_version) AS low, argMax(close, ingest_version) AS close, "
        "argMax(pct_chg, ingest_version) AS pct_chg, argMax(volume, ingest_version) AS volume, "
        "argMax(amount, ingest_version) AS amount "
        f"FROM stock_daily WHERE market = {{mkt:String}} AND date >= {{d0:Date}} AND date <= {{d1:Date}}{sym_filter} "
        "GROUP BY symbol, date ORDER BY symbol, date FORMAT JSON"
    )
    raw_rows = ch.query_json(sql, params)
    by_sym: dict[str, list[dict[str, Any]]] = {}
    for r in raw_rows:
        by_sym.setdefault(str(r["symbol"]), []).append(r)

    compute_started = time.monotonic()
    ver = int(time.time() * 1000)
    out_rows: list[dict[str, Any]] = []
    for sym, bars in by_sym.items():
        out_rows.extend(
            compute_indicators_for_symbol(args.market, sym, bars, emit_last_n=args.days, ingest_version=ver)
        )

    rows_written = 0
    if not args.dry_run:
        step = max(args.batch_size, 100)
        for i in range(0, len(out_rows), step):
            batch = out_rows[i : i + step]
            payload = ("\n".join(json.dumps(r, ensure_ascii=False) for r in batch) + "\n").encode("utf-8")
            ch.execute("INSERT INTO stock_daily_indicator FORMAT JSONEachRow", body=payload)
            rows_written += len(batch)

    compute_elapsed_ms = int(round((time.monotonic() - compute_started) * 1000))
    elapsed_ms = int(round((time.monotonic() - started) * 1000))
    missing = detect_missing(requested_symbols, by_sym)
    summary = build_indicator_summary(
        market=args.market,
        days=args.days,
        dry_run=args.dry_run,
        symbols_requested=requested_symbols,
        symbols_covered=len(by_sym),
        rows_computed=len(out_rows),
        rows_written=rows_written,
        elapsed_ms=elapsed_ms,
        compute_elapsed_ms=compute_elapsed_ms,
        missing=missing,
        rollup_since=rollup_since,
        samples=out_rows[:5] if args.dry_run else None,
    )
    print(json.dumps(summary, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
