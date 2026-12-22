#!/usr/bin/env python3
"""收盘日频技术指标宽表计算回填脚本（stock_daily -> stock_daily_indicator，ClickHouse V3）。

用途：
  每日收盘后拉取全市场（或指定标的）近 ~120 交易日日线，计算：
  - MA5 / MA10 / MA20 / MA60 与 ma_bull（多头排列：MA5 > MA10 > MA20 且 close >= MA5）
  - MACD（EMA12/EMA26/DEA9/HIST）与 macd_cross（1=金叉 / -1=死叉 / 0=无交叉）
  - RSI14（14 日相对强弱指标）
  - vol_ratio_5d（当日量 / 前 5 日均量）
  - high_20d / high_60d / is_new_high_20d / is_new_high_60d
  - consec_up_days / consec_down_days（连续涨跌天数）
  通过 ClickHouse HTTP JSONEachRow 幂等写入 stock_daily_indicator（ReplacingMergeTree(ingest_version)）。

用法：
  python3 scripts/daily/compute_daily_indicators.py --market A_SHARE --days 5
  python3 scripts/daily/compute_daily_indicators.py --symbols 600519,000001 --dry-run
  python3 scripts/daily/compute_daily_indicators.py --rollup-kline --days 3  # 先从 1m kline_local 聚合补齐 stock_daily

环境：
  HQ_CLICKHOUSE_URL（默认 http://127.0.0.1:23004）
  HQ_CLICKHOUSE_USER（默认 hqpush）
  HQ_CLICKHOUSE_PASSWORD（默认空/hqpush）
"""
from __future__ import annotations

import argparse
import base64
import datetime
import json
import os
import sys
import time
import urllib.parse
import urllib.request
from typing import Any

# 允许纯计算函数被 pytest 直接 import，不强依赖 ClickHouse 网络连接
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
    gains: list[float] = []
    losses: list[float] = []
    for i in range(1, period + 1):
        delta = closes[i] - closes[i - 1]
        gains.append(max(delta, 0.0))
        losses.append(max(-delta, 0.0))
    avg_gain = sum(gains) / period
    avg_loss = sum(losses) / period

    def _to_rsi(g: float, l: float) -> float:
        if l == 0.0:
            return 100.0 if g > 0.0 else 50.0
        rs = g / l
        return round(100.0 - 100.0 / (1.0 + rs), 2)

    out[period] = _to_rsi(avg_gain, avg_loss)
    for i in range(period + 1, n):
        delta = closes[i] - closes[i - 1]
        g = max(delta, 0.0)
        l = max(-delta, 0.0)
        avg_gain = (avg_gain * (period - 1) + g) / period
        avg_loss = (avg_loss * (period - 1) + l) / period
        out[i] = _to_rsi(avg_gain, avg_loss)
    return out


def compute_indicators_for_symbol(
    market: str,
    symbol: str,
    bars: list[dict[str, Any]],
    emit_last_n: int = 1,
    ingest_version: int | None = None,
) -> list[dict[str, Any]]:
    """对单只标的按 date 升序的日线列表计算指标行，返回最近 emit_last_n 个交易日记录。"""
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
    dif = [a - b for a, b in zip(ema12, ema26)]
    dea = _ema_series(dif, 9)
    rsi14 = _rsi14_series(closes, 14)

    # 预先计算连续涨跌天数（以 pct_chg > 0 / < 0 为主，pct_chg == 0 时回落与前收盘比较）
    # 边界精确：上涨清零连跌计数、下跌清零连涨计数、平盘两者均归零。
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
        else:
            consec_up[i] = 0
            consec_down[i] = 0

    ver = ingest_version if ingest_version is not None else int(time.time() * 1000)
    start_idx = max(0, n - max(emit_last_n, 1))
    rows: list[dict[str, Any]] = []

    for i in range(start_idx, n):
        c = closes[i]

        def _sma(win: int) -> float:
            if i + 1 < win:
                return 0.0
            return round(sum(closes[i + 1 - win : i + 1]) / win, 4)

        ma5 = _sma(5)
        ma10 = _sma(10)
        ma20 = _sma(20)
        ma60 = _sma(60)
        ma_bull = 1 if (i + 1 >= 20 and ma5 > ma10 > ma20 and c >= ma5) else 0

        d_now = round(dif[i], 4)
        e_now = round(dea[i], 4)
        h_now = round((dif[i] - dea[i]) * 2.0, 4)
        macd_cross = 0
        if i + 1 >= 26:  # 至少走完慢线 EMA26 周期（26 根 bar）再判金叉/死叉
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

        rows.append({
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
            "macd_dif": d_now,
            "macd_dea": e_now,
            "macd_hist": h_now,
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
        })
    return rows


def compute_indicators_for_series(
    bars: list[dict[str, Any]],
    market: str = "A_SHARE",
    symbol: str = "",
) -> dict[str, Any] | None:
    """兼容单日最新行接口（返回序列最后一日的指标字典；空序列返回 None）。"""
    rows = compute_indicators_for_symbol(market, symbol, bars, emit_last_n=1)
    return rows[-1] if rows else None


class CHClient:
    def __init__(self, url: str, user: str, password: str) -> None:
        self.url = url.rstrip("/")
        self.headers: dict[str, str] = {}
        if password:
            tok = base64.b64encode(f"{user}:{password}".encode("utf-8")).decode("ascii")
            self.headers["Authorization"] = f"Basic {tok}"

    def query_json(self, sql: str, params: dict[str, str]) -> list[dict[str, Any]]:
        qs = {"query": sql}
        for k, v in params.items():
            qs[f"param_{k}"] = v
        req = urllib.request.Request(
            f"{self.url}/?{urllib.parse.urlencode(qs)}", headers=self.headers, method="GET"
        )
        with urllib.request.urlopen(req, timeout=30) as resp:
            return json.loads(resp.read().decode("utf-8")).get("data", [])

    def execute(self, sql: str, body: bytes | None = None, params: dict[str, str] | None = None) -> None:
        qs = {"query": sql}
        if params:
            for k, v in params.items():
                qs[f"param_{k}"] = v
        headers = {**self.headers, "Content-Type": "application/json; charset=utf-8"}
        req = urllib.request.Request(
            f"{self.url}/?{urllib.parse.urlencode(qs)}",
            data=body if body is not None else b"",
            headers=headers,
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=60) as resp:
            resp.read()


def rollup_kline_to_daily(ch: CHClient, market: str, since_date: str) -> None:
    """可选：从 kline_local 1m K 线聚合补齐 stock_daily（适配无单独日线回填任务场景）。"""
    ver = str(int(time.time() * 1000))
    sql = """
INSERT INTO stock_daily (market, symbol, date, open, high, low, close, pre_close, pct_chg, volume, amount, ingest_version)
SELECT
  market,
  symbol,
  toDate(toDateTime(intDiv(begin_ts, 1000), 'Asia/Shanghai')) AS date,
  argMin(open, begin_ts) AS open,
  max(high) AS high,
  min(low) AS low,
  argMax(close, begin_ts) AS close,
  argMin(open, begin_ts) AS pre_close,
  if(argMin(open, begin_ts) > 0,
     (argMax(close, begin_ts) - argMin(open, begin_ts)) / argMin(open, begin_ts) * 100.0, 0.0) AS pct_chg,
  sum(volume) AS volume,
  sum(amount) AS amount,
  {ver:UInt64} AS ingest_version
FROM kline_local
WHERE market = {mkt:String} AND period_min = 1
  AND toDate(toDateTime(intDiv(begin_ts, 1000), 'Asia/Shanghai')) >= {d0:Date}
GROUP BY market, symbol, date
"""
    ch.execute(sql, params={"mkt": market, "d0": since_date, "ver": ver})


def detect_missing(
    requested_symbols: list[str],
    by_symbol: dict[str, list[dict[str, Any]]],
    min_bars: int = MIN_BARS_FOR_FULL_INDICATORS,
) -> dict[str, Any]:
    """识别覆盖缺口与历史不足告警（用于结构化日志摘要）。"""
    missing_symbols: list[str] = []
    insufficient: list[dict[str, Any]] = []
    warnings: list[dict[str, Any]] = []

    for sym in requested_symbols:
        if not by_symbol.get(sym):
            missing_symbols.append(sym)
            warnings.append({"type": "missing_symbol", "symbol": sym,
                             "message": "no stock_daily rows in requested window"})
    for sym, bars in sorted(by_symbol.items()):
        if not bars:
            if sym not in missing_symbols:
                missing_symbols.append(sym)
                warnings.append({"type": "missing_symbol", "symbol": sym,
                                 "message": "empty bar series"})
            continue
        if len(bars) < min_bars:
            item = {"symbol": sym, "bars": len(bars), "required": min_bars}
            insufficient.append(item)
            warnings.append({"type": "insufficient_history", **item,
                             "message": "insufficient bars for full MA60/MACD window"})
        for bar in bars:
            missing_fields = [k for k in ("date", "open", "high", "low", "close", "volume")
                              if bar.get(k) is None]
            if missing_fields:
                warnings.append({"type": "missing_fields", "symbol": sym,
                                 "date": str(bar.get("date")),
                                 "fields": missing_fields})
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
    """生成计算耗时/覆盖标的数/缺失告警结构化摘要。"""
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
        "covered_symbols": symbols_covered,
        "rows_computed": rows_computed,
        "rows_written": rows_written,
        "elapsed_ms": elapsed_ms,
        "duration_ms": elapsed_ms,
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
    ap = argparse.ArgumentParser(description="收盘计算日频技术指标宽表写入 stock_daily_indicator")
    ap.add_argument("--market", default="A_SHARE")
    ap.add_argument("--symbols", default="", help="逗号分隔标的代码（留空=全市场）")
    ap.add_argument("--days", type=int, default=1, help="重算最近 N 个交易日并落库（默认 1=最新交易日）")
    ap.add_argument("--lookback", type=int, default=DEFAULT_LOOKBACK_CALENDAR_DAYS, help="拉取日线自然日窗口")
    ap.add_argument("--rollup-kline", action="store_true", help="先从 kline_local 1m 聚合补齐 stock_daily")
    ap.add_argument("--batch-size", type=int, default=1000)
    ap.add_argument("--dry-run", action="store_true", help="仅计算打印前 5 条，不写入 ClickHouse")
    args = ap.parse_args()

    started = time.monotonic()
    rollup_since: str | None = None
    ch = CHClient(
        url=os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004"),
        user=os.environ.get("HQ_CLICKHOUSE_USER", "hqpush"),
        password=os.environ.get("HQ_CLICKHOUSE_PASSWORD", ""),
    )
    d1 = datetime.date.today().isoformat()
    d0 = (datetime.date.today() - datetime.timedelta(days=max(args.lookback, 90))).isoformat()

    if args.rollup_kline and not args.dry_run:
        rollup_since = (datetime.date.today() - datetime.timedelta(days=max(args.days * 2, 7))).isoformat()
        rollup_kline_to_daily(ch, args.market, rollup_since)

    params = {"mkt": args.market, "d0": d0, "d1": d1}
    sym_filter = ""
    requested_symbols: list[str] = []
    if args.symbols.strip():
        syms = [s.strip() for s in args.symbols.split(",") if s.strip()]
        requested_symbols = [s for s in syms if s.replace(".", "").replace("-", "").isalnum()]
        safe_syms = requested_symbols
        params["syms"] = "[" + ",".join(f"'{s}'" for s in safe_syms) + "]"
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
        out_rows.extend(compute_indicators_for_symbol(args.market, sym, bars, emit_last_n=args.days, ingest_version=ver))

    rows_written = 0
    if not args.dry_run:
        for i in range(0, len(out_rows), max(args.batch_size, 100)):
            batch = out_rows[i : i + max(args.batch_size, 100)]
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
    sys.exit(main())
