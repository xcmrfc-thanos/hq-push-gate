#!/usr/bin/env python3
"""每日 15:30 K线对账：东财 K 线 vs ClickHouse kline_local，按复权基准分组比较。

为什么按基准分组（docs/09 §5.1）：CK 规范存储为不复权（fqt=0）；源请求前复权（fqt=1）时
历史 bar 随因子变化整体漂移，跨基准直接比较必出假差异。本脚本仅在"两侧同基准"的分组内
报告差异，其余分组降级为 advisory（CK 无该基准存储 ≠ 数据缺失）。

支持多周期聚合核对（--periods 1m,5m,15m,60m,1d，默认 1d 保持原行为向后兼容）。
输出：data/reconcile/report-<时间戳>.json（含缺口补拉清单与逐周期差异汇总）。
用法：
  py -3 scripts/reconcile/kline_reconcile.py --symbols 600000,000001 --days 10
  py -3 scripts/reconcile/kline_reconcile.py --symbols 600000 --days 5 --periods 1m,5m,15m,60m,1d
"""
import argparse
import datetime
import json
import time
import urllib.parse
from pathlib import Path

import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "backfill"))
from netguard import external_get_json_multi, local_ck_query  # noqa: E402

ALLOWED_HOSTS = {"push2his.eastmoney.com", "push2delay.eastmoney.com"}
HOSTS = ["push2his.eastmoney.com", "push2delay.eastmoney.com"]
REPORT_DIR = Path(__file__).resolve().parents[2] / "data" / "reconcile"
PRICE_TOL = 1e-6

DAILY_SQL = ("SELECT toStartOfDay(toDateTime(intDiv(begin_ts,1000),'Asia/Shanghai')) AS d,"
             " argMin(open, begin_ts) AS open, max(high) AS high, min(low) AS low,"
             " argMax(close, begin_ts) AS close"
             " FROM kline_local WHERE market='A_SHARE' AND symbol={sym:String}"
             " AND period_min=1 GROUP BY d ORDER BY d DESC LIMIT {lim:UInt32} FORMAT JSON")

PERIOD_SQL = ("SELECT toDateTime(intDiv(begin_ts,1000),'Asia/Shanghai') AS t,"
              " argMin(open, begin_ts) AS open, max(high) AS high, min(low) AS low,"
              " argMax(close, begin_ts) AS close"
              " FROM kline_local WHERE market='A_SHARE' AND symbol={sym:String}"
              " AND period_min={pmin:UInt16} GROUP BY t ORDER BY t DESC"
              " LIMIT {lim:UInt32} FORMAT JSON")

# period -> ClickHouse 存储 period_min / 东财 klt / 秒数 / 每交易日大致 bar 数
PERIOD_SPECS = {
    "1m": {"period_min": 1, "klt": 1, "seconds": 60, "bars_per_day": 240},
    "5m": {"period_min": 5, "klt": 5, "seconds": 300, "bars_per_day": 48},
    "15m": {"period_min": 15, "klt": 15, "seconds": 900, "bars_per_day": 16},
    "30m": {"period_min": 30, "klt": 30, "seconds": 1800, "bars_per_day": 8},
    "60m": {"period_min": 60, "klt": 60, "seconds": 3600, "bars_per_day": 4},
    "1d": {"period_min": 1440, "klt": 101, "seconds": 86400, "bars_per_day": 1},
}
PERIOD_ALIASES = {
    "1": "1m", "m1": "1m",
    "5": "5m", "m5": "5m",
    "15": "15m", "m15": "15m",
    "30": "30m", "m30": "30m",
    "60": "60m", "1h": "60m", "h1": "60m", "m60": "60m",
    "d": "1d", "1d": "1d", "day": "1d", "daily": "1d", "1440": "1d", "d1": "1d",
}


def parse_periods(raw: str | None) -> list[str]:
    """解析 --periods：支持逗号分隔、别名归一化、去重并保持顺序；默认 1d。"""
    text = (raw or "").strip()
    if not text:
        return ["1d"]
    periods: list[str] = []
    for part in text.split(","):
        token = part.strip().lower()
        if not token:
            continue
        normalized = PERIOD_ALIASES.get(token, token)
        if normalized not in PERIOD_SPECS:
            supported = ",".join(PERIOD_SPECS)
            raise ValueError(f"unsupported period {part.strip()!r}; supported: {supported}")
        if normalized not in periods:
            periods.append(normalized)
    if not periods:
        raise ValueError("no valid periods specified")
    return periods


def secid(symbol: str) -> str:
    return ("1." if symbol[0] == "6" else "0.") + symbol


def _source_limit(days: int, period: str) -> int:
    spec = PERIOD_SPECS[period]
    if period == "1d":
        return max(days, 1)
    return max(1, min(max(days, 1) * spec["bars_per_day"], 10000))


def _parse_source_time(label: str, period: str) -> int:
    if period == "1d" or len(label) <= 10:
        fmt = "%Y-%m-%d"
    elif label.count(":") == 2:
        fmt = "%Y-%m-%d %H:%M:%S"
    else:
        fmt = "%Y-%m-%d %H:%M"
    parsed = time.strptime(label, fmt)
    return int(time.mktime(parsed)) * 1000


def fetch_source_period(symbol: str, days: int, period: str = "1d", fqt: int = 0) -> dict[int, dict]:
    """东财 K 线（多周期 klt）。返回 {ts_ms: bar}；1d 保持原 fetch_source_daily。"""
    if period not in PERIOD_SPECS:
        raise ValueError(f"unsupported period: {period}")
    if period == "1d":
        return fetch_source_daily(symbol, days, fqt)
    spec = PERIOD_SPECS[period]
    qs = urllib.parse.urlencode({
        "secid": secid(symbol), "klt": spec["klt"], "fqt": fqt,
        "lmt": str(_source_limit(days, period)), "end": "20500101",
        "fields1": "f1,f2,f3",
        "fields2": "f51,f52,f53,f54,f55,f56,f57",
    })
    urls = [f"https://{h}/api/qt/stock/kline/get?{qs}" for h in HOSTS]
    data = external_get_json_multi(urls, ALLOWED_HOSTS).get("data") or {}
    out: dict[int, dict] = {}
    for row in data.get("klines") or []:
        p = row.split(",")
        key = _parse_source_time(p[0], period)
        out[key] = {"open": float(p[1]), "high": float(p[3]),
                    "low": float(p[4]), "close": float(p[2])}
    return out


def fetch_source_daily(symbol: str, days: int, fqt: int) -> dict[int, dict]:
    """东财日K（klt=101）。返回 {day_ts: bar}；复权基准由 fqt 决定（0 不复权 / 1 前复权）。"""
    qs = urllib.parse.urlencode({
        "secid": secid(symbol), "klt": 101, "fqt": fqt,
        "lmt": str(days), "end": "20500101", "fields1": "f1,f2,f3",
        "fields2": "f51,f52,f53,f54,f55,f56,f57",
    })
    urls = [f"https://{h}/api/qt/stock/kline/get?{qs}" for h in HOSTS]
    data = external_get_json_multi(urls, ALLOWED_HOSTS).get("data") or {}
    out: dict[int, dict] = {}
    for row in data.get("klines") or []:
        p = row.split(",")
        day = time.strptime(p[0], "%Y-%m-%d")
        key = int(time.mktime(day)) * 1000
        out[key] = {"open": float(p[1]), "high": float(p[3]),
                    "low": float(p[4]), "close": float(p[2])}
    return out


def _parse_ck_time(row: dict, period: str) -> int:
    label = row.get("d") if period == "1d" else row.get("t")
    text = str(label)
    if len(text) <= 10:
        parsed = time.strptime(text, "%Y-%m-%d")
    elif text.count(":") == 1:
        parsed = time.strptime(text, "%Y-%m-%d %H:%M")
    elif text.count(":") == 2:
        parsed = time.strptime(text, "%Y-%m-%d %H:%M:%S")
    else:
        parsed = time.strptime(text, "%Y-%m-%d")
    return int(time.mktime(parsed)) * 1000


def ck_daily(base_url: str, symbol: str, days: int) -> dict[int, dict]:
    """CK 1m 滚动日K（不复权基准；argMin/argMax 定首尾）。参数化查询，symbol 不入 SQL 文本。"""
    params = {"query": DAILY_SQL, "param_sym": symbol, "param_lim": str(days)}
    resp = local_ck_query(base_url, params)
    rows = resp.get("data", []) if isinstance(resp, dict) else resp
    out: dict[int, dict] = {}
    for r in rows:
        key = _parse_ck_time(r, "1d")
        out[key] = {"open": float(r["open"]), "high": float(r["high"]),
                    "low": float(r["low"]), "close": float(r["close"])}
    return out


def aggregate_bars(bars: dict[int, dict], bucket_ms: int) -> dict[int, dict]:
    """把 {ts_ms: OHLC} 聚合到更粗周期桶（开=首、收=尾、高=max、低=min）。"""
    if bucket_ms <= 0:
        raise ValueError("bucket_ms must be > 0")
    grouped: dict[int, list[tuple[int, dict]]] = {}
    for ts, bar in bars.items():
        bucket = (int(ts) // bucket_ms) * bucket_ms
        grouped.setdefault(bucket, []).append((int(ts), bar))
    out: dict[int, dict] = {}
    for bucket, items in grouped.items():
        items.sort(key=lambda x: x[0])
        out[bucket] = {
            "open": float(items[0][1]["open"]),
            "high": max(float(b["high"]) for _, b in items),
            "low": min(float(b["low"]) for _, b in items),
            "close": float(items[-1][1]["close"]),
        }
    return out


def ck_period(base_url: str, symbol: str, days: int, period: str = "1d") -> dict[int, dict]:
    """CK 对应周期 K 线；1d 保持原 ck_daily 口径，其他周期查对应 period_min。"""
    if period not in PERIOD_SPECS:
        raise ValueError(f"unsupported period: {period}")
    if period == "1d":
        return ck_daily(base_url, symbol, days)
    spec = PERIOD_SPECS[period]
    params = {
        "query": PERIOD_SQL,
        "param_sym": symbol,
        "param_pmin": str(spec["period_min"]),
        "param_lim": str(_source_limit(days, period)),
    }
    resp = local_ck_query(base_url, params)
    rows = resp.get("data", []) if isinstance(resp, dict) else resp
    out: dict[int, dict] = {}
    for r in rows:
        key = _parse_ck_time(r, period)
        out[key] = {"open": float(r["open"]), "high": float(r["high"]),
                    "low": float(r["low"]), "close": float(r["close"])}
    return out


def _format_bar_key(key_ms: int, period: str) -> str:
    if period == "1d":
        return time.strftime("%Y-%m-%d", time.localtime(key_ms / 1000))
    return time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(key_ms / 1000))


def compare(symbol: str, src: dict, dst: dict, period: str = "1d") -> list[dict]:
    issues = []
    for day, sb in sorted(src.items()):
        db = dst.get(day)
        day_str = _format_bar_key(day, period)
        if db is None:
            issues.append({"symbol": symbol, "period": period, "day": day_str,
                           "type": "missing_in_ck", "basis": "raw"})
            continue
        for k in ("open", "high", "low", "close"):
            if abs(sb[k] - db[k]) > PRICE_TOL * max(1.0, abs(sb[k])):
                issues.append({"symbol": symbol, "period": period, "day": day_str,
                               "type": f"mismatch_{k}", "basis": "raw",
                               "source": sb[k], "ck": db[k]})
    return issues


def _period_summary(period: str, symbols: list[str], checked: int, period_issues: list[dict]) -> dict:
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
    import os
    ap = argparse.ArgumentParser(description="东财 K 线与 ClickHouse kline_local 多周期对账")
    ap.add_argument("--symbols", required=True)
    ap.add_argument("--days", type=int, default=10, help="对账回看交易日数")
    ap.add_argument("--ck", default=os.environ.get("HQ_CLICKHOUSE_URL", "http://localhost:23004"))
    ap.add_argument(
        "--periods",
        default="1d",
        help="逗号分隔周期：1m,5m,15m,60m,1d（默认 1d 保持原行为）",
    )
    args = ap.parse_args(argv)
    try:
        periods = parse_periods(args.periods)
    except ValueError as exc:
        ap.error(str(exc))

    issues: list[dict] = []
    advisory: list[dict] = []
    period_issues_map: dict[str, list[dict]] = {p: [] for p in periods}
    checked_map: dict[str, int] = {p: 0 for p in periods}
    symbols = [s.strip() for s in args.symbols.split(",") if s.strip()]

    for pi, period in enumerate(periods):
        for si, sym in enumerate(symbols):
            # 基准分组：raw（fqt=0）为两侧共同基准，参与硬比较；前复权（fqt=1）CK 无独立存储，
            # 只做 advisory，不与 raw 数据比较（避免复权漂移假差异）
            src_raw = fetch_source_period(sym, args.days, period, fqt=0)
            dst_raw = ck_period(args.ck, sym, args.days, period)
            checked_map[period] += len(src_raw)
            found = compare(sym, src_raw, dst_raw, period=period)
            period_issues_map[period].extend(found)
            issues.extend(found)

            # 仅在日线周期保留原有前复权 advisory 语义，避免对多周期引入额外请求
            if period == "1d":
                src_fq = fetch_source_daily(sym, args.days, fqt=1)
                if src_fq and not dst_raw:
                    advisory.append({"symbol": sym, "basis": "fq1", "note": "no ck coverage"})
            if si < len(symbols) - 1 or pi < len(periods) - 1:
                time.sleep(0.8)

    refill = sorted({x["symbol"] for x in issues if x["type"] == "missing_in_ck"})
    period_summaries = {
        p: _period_summary(p, symbols, checked_map[p], period_issues_map[p])
        for p in periods
    }
    report = {
        "generated_at": time.strftime("%Y-%m-%dT%H:%M:%S"),
        "lookback_days": args.days,
        "periods": periods,
        "symbols": symbols,
        "issues": issues,
        "advisory": advisory,
        # 缺口补拉清单：直接重跑 eastmoney_1m.py --symbols <refill>
        "refill": refill,
        "period_summaries": period_summaries,
        "summary": {
            "periods": period_summaries,
            "total_issues": len(issues),
            "advisory": len(advisory),
            "refill_symbols": len(refill),
        },
    }
    REPORT_DIR.mkdir(parents=True, exist_ok=True)
    out = REPORT_DIR / f"report-{time.strftime('%Y%m%d-%H%M%S')}.json"
    out.write_text(json.dumps(report, ensure_ascii=False, indent=1), encoding="utf-8")
    print(f"issues={len(issues)} advisory={len(advisory)} refill={len(report['refill'])}")
    print(f"report: {out}")
    print("summary: " + json.dumps(report["summary"], ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())
