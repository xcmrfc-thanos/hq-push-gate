#!/usr/bin/env python3
"""收盘日线聚合与技术指标宽表计算（docs/14 P2-1 & 收口 docs/12 T1 收盘聚合尾项）。

职责：
1. 可选将 kline_local(period_min=1) 按交易日聚合写入 stock_daily；
2. 读取 stock_daily 近 N 日日线，计算全市场技术指标宽表并批量写入 ClickHouse stock_daily_indicator：
   - 均线：MA5 / MA10 / MA20 / MA60 / 多头排列（ma_bull）
   - 动量：MACD(12,26,9) DIF/DEA/HIST/金叉(+1)/死叉(-1)、RSI14
   - 量价形态：5日量比（vol_ratio_5d）、20/60日新高（is_new_high_20d/60d）、连涨/连跌天数

纯计算函数 compute_indicators_for_series() 无外部 IO，可直接单测。

用法：
  python3 scripts/daily/compute_daily_indicators.py --aggregate-close --date 2026-12-15
"""
from __future__ import annotations

import argparse
import datetime
import json
import os
import time
import urllib.parse
import urllib.request
from typing import Any


def _ema_series(values: list[float], span: int) -> list[float]:
    if not values:
        return []
    alpha = 2.0 / (span + 1.0)
    out = [values[0]]
    for v in values[1:]:
        out.append(alpha * v + (1.0 - alpha) * out[-1])
    return out


def compute_indicators_for_series(bars: list[dict[str, Any]], market: str = "A_SHARE",
                                  symbol: str = "") -> dict[str, Any] | None:
    """对单只标的按日期升序排列的日线序列计算最新交易日的技术指标快照。

    bars 每项至少包含：date, open, high, low, close, pct_chg, volume, amount。
    """
    if not bars:
        return None
    closes = [float(b["close"]) for b in bars]
    highs = [float(b["high"]) for b in bars]
    volumes = [float(b["volume"]) for b in bars]
    n = len(bars)
    last = bars[-1]

    def sma(period: int) -> float:
        if n < period:
            return round(sum(closes) / n, 4)
        return round(sum(closes[-period:]) / period, 4)

    ma5 = sma(5)
    ma10 = sma(10)
    ma20 = sma(20)
    ma60 = sma(60)
    ma_bull = 1 if (n >= 20 and ma5 > ma10 > ma20 and closes[-1] >= ma5) else 0

    # MACD(12, 26, 9)
    ema12 = _ema_series(closes, 12)
    ema26 = _ema_series(closes, 26)
    dif_series = [a - b for a, b in zip(ema12, ema26)]
    dea_series = _ema_series(dif_series, 9)
    dif = round(dif_series[-1], 4)
    dea = round(dea_series[-1], 4)
    hist = round((dif_series[-1] - dea_series[-1]) * 2.0, 4)
    macd_cross = 0
    if n >= 2:
        prev_diff = dif_series[-2] - dea_series[-2]
        cur_diff = dif_series[-1] - dea_series[-1]
        if prev_diff <= 0 and cur_diff > 0:
            macd_cross = 1
        elif prev_diff >= 0 and cur_diff < 0:
            macd_cross = -1

    # RSI14（Wilder 简化近 14 日均值）
    rsi14 = 50.0
    if n >= 2:
        period = min(14, n - 1)
        gains = []
        losses = []
        for i in range(n - period, n):
            diff = closes[i] - closes[i - 1]
            gains.append(max(diff, 0.0))
            losses.append(max(-diff, 0.0))
        avg_gain = sum(gains) / period
        avg_loss = sum(losses) / period
        if avg_loss == 0:
            rsi14 = 100.0 if avg_gain > 0 else 50.0
        else:
            rs = avg_gain / avg_loss
            rsi14 = round(100.0 - 100.0 / (1.0 + rs), 2)

    # 5 日量比（当日成交量 / 前 5 日均量）
    if n >= 6:
        avg_vol5 = sum(volumes[-6:-1]) / 5.0
        vol_ratio_5d = round(volumes[-1] / avg_vol5, 3) if avg_vol5 > 0 else 0.0
    else:
        vol_ratio_5d = 1.0

    # 20/60 日新高（收盘价 >= 近 N 日最高价）
    high_20d = max(highs[-min(20, n):])
    high_60d = max(highs[-min(60, n):])
    is_new_high_20d = 1 if (n >= 20 and closes[-1] >= high_20d) else 0
    is_new_high_60d = 1 if (n >= 60 and closes[-1] >= high_60d) else 0

    # 连续收阳（或涨跌幅 > 0）/ 连续收阴天数
    consec_up = 0
    for b in reversed(bars):
        if float(b["pct_chg"]) > 0:
            consec_up += 1
        else:
            break
    consec_down = 0
    for b in reversed(bars):
        if float(b["pct_chg"]) < 0:
            consec_down += 1
        else:
            break

    return {
        "market": market,
        "symbol": symbol or str(last.get("symbol", "")),
        "date": str(last["date"]),
        "close": float(last["close"]),
        "pct_chg": float(last["pct_chg"]),
        "volume": float(last["volume"]),
        "amount": float(last["amount"]),
        "ma5": ma5,
        "ma10": ma10,
        "ma20": ma20,
        "ma60": ma60,
        "ma_bull": ma_bull,
        "macd_dif": dif,
        "macd_dea": dea,
        "macd_hist": hist,
        "macd_cross": macd_cross,
        "rsi14": rsi14,
        "vol_ratio_5d": vol_ratio_5d,
        "high_20d": round(high_20d, 4),
        "high_60d": round(high_60d, 4),
        "is_new_high_20d": is_new_high_20d,
        "is_new_high_60d": is_new_high_60d,
        "consec_up_days": consec_up,
        "consec_down_days": consec_down,
        "ingest_version": int(time.time() * 1_000_000),
    }


def _ck_exec(base_url: str, user: str, password: str, sql: str, body: bytes | None = None,
             params: dict[str, str] | None = None) -> str:
    import base64

    qs = "query=" + urllib.parse.quote(sql)
    for k, v in (params or {}).items():
        qs += f"&param_{k}=" + urllib.parse.quote(v)
    req = urllib.request.Request(
        f"{base_url.rstrip('/')}/?{qs}",
        data=body,
        method="POST" if body is not None else "GET",
    )
    tok = base64.b64encode(f"{user}:{password}".encode()).decode()
    req.add_header("Authorization", f"Basic {tok}")
    with urllib.request.urlopen(req, timeout=30) as resp:  # noqa: S310 内网受控 CK 地址
        return resp.read().decode("utf-8")


def aggregate_1m_to_daily(base_url: str, user: str, password: str, market: str, trade_date: str) -> None:
    """将 kline_local 1m 聚合为当日 stock_daily（收口 docs/12 T1 收盘聚合项）。"""
    version = str(int(time.time() * 1_000_000))
    sql = """
INSERT INTO stock_daily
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
     (argMax(close, begin_ts) - argMin(open, begin_ts)) / argMin(open, begin_ts) * 100.0,
     0.0) AS pct_chg,
  sum(volume) AS volume,
  sum(amount) AS amount,
  {ver:UInt64} AS ingest_version
FROM kline_local
WHERE market = {mkt:String}
  AND period_min = 1
  AND toDate(toDateTime(intDiv(begin_ts, 1000), 'Asia/Shanghai')) = {d:Date}
GROUP BY market, symbol, date
"""
    _ck_exec(base_url, user, password, sql, body=b"", params={"mkt": market, "d": trade_date, "ver": version})


def run_batch(base_url: str, user: str, password: str, market: str, trade_date: str, lookback_days: int = 120) -> int:
    d1 = datetime.date.fromisoformat(trade_date)
    d0 = (d1 - datetime.timedelta(days=lookback_days)).isoformat()
    sql = """
SELECT symbol, toString(date) AS date, open, high, low, close, pct_chg, volume, amount
FROM stock_daily FINAL
WHERE market = {mkt:String} AND date >= {d0:Date} AND date <= {d1:Date}
ORDER BY symbol, date
FORMAT JSON
"""
    raw = _ck_exec(base_url, user, password, sql, params={"mkt": market, "d0": d0, "d1": trade_date})
    rows = json.loads(raw).get("data", [])
    by_sym: dict[str, list[dict[str, Any]]] = {}
    for r in rows:
        by_sym.setdefault(r["symbol"], []).append(r)

    out_lines: list[str] = []
    for sym, bars in by_sym.items():
        ind = compute_indicators_for_series(bars, market=market, symbol=sym)
        if ind is not None:
            out_lines.append(json.dumps(ind, ensure_ascii=False))
    if not out_lines:
        return 0
    payload = ("\n".join(out_lines) + "\n").encode("utf-8")
    _ck_exec(base_url, user, password, "INSERT INTO stock_daily_indicator FORMAT JSONEachRow", body=payload)
    return len(out_lines)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--market", default="A_SHARE")
    ap.add_argument("--date", default=datetime.date.today().isoformat())
    ap.add_argument("--aggregate-close", action="store_true", help="先从 1m kline_local 聚合当日 stock_daily")
    ap.add_argument("--lookback-days", type=int, default=120)
    args = ap.parse_args()

    url = os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004")
    user = os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
    password = os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
    if args.aggregate_close:
        aggregate_1m_to_daily(url, user, password, args.market, args.date)
    n = run_batch(url, user, password, args.market, args.date, args.lookback_days)
    print(f"stock_daily_indicator computed: {n} symbols ({args.market} {args.date})")


if __name__ == "__main__":
    main()
