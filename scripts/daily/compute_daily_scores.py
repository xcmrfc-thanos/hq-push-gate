#!/usr/bin/env python3
"""Compute deterministic 4-dimension daily objective scores (Winsorize 1%/99% + percentile 0..100).

Pure statistics (zero LLM calls). Writes CK ``stock_daily_score`` and PG ``symbol_score_latest``.
Usage: python3 scripts/daily/compute_daily_scores.py [--dry-run] [--symbols ...] [--batch-size 250]
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import math
import os
import sys
import time
import urllib.parse
import urllib.request
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.ck import ck_insert_body, ck_post_text  # noqa: E402
from scripts._lib.pg import pg_connect  # noqa: E402

SHANGHAI_TZ = ZoneInfo("Asia/Shanghai")
SCORE_DISCLAIMER = "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。"
DEFAULT_WEIGHTS: dict[str, int] = {"fundamental": 25, "capital": 25, "news": 25, "behavior": 25}
BEHAVIOR_NATURE = "neutral_style_profile"
MIN_INDUSTRY_PEERS, BEHAVIOR_WINDOW_DAYS, BEHAVIOR_CALENDAR_LOOKBACK = 5, 120, 210
NEWS_BASELINE, NEWS_POS_DELTA, NEWS_NEG_DELTA, MAX_NEWS_CITATIONS = 50.0, 6.0, 8.0, 5
PG_UPSERT_SCORE_SQL = (
    "INSERT INTO symbol_score_latest (market, symbol, score_date, total_score, fundamental_score, "
    "capital_score, news_score, behavior_score, weights_json, factors_json) "
    "VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s::jsonb, %s::jsonb) "
    "ON CONFLICT (market, symbol) DO UPDATE SET score_date = EXCLUDED.score_date, "
    "total_score = EXCLUDED.total_score, fundamental_score = EXCLUDED.fundamental_score, "
    "capital_score = EXCLUDED.capital_score, news_score = EXCLUDED.news_score, "
    "behavior_score = EXCLUDED.behavior_score, weights_json = EXCLUDED.weights_json, "
    "factors_json = EXCLUDED.factors_json"
)
SQL_DAILY = (
    "SELECT symbol, toString(date), argMax(open, ingest_version), argMax(high, ingest_version), "
    "argMax(low, ingest_version), argMax(close, ingest_version), argMax(pre_close, ingest_version), "
    "argMax(pct_chg, ingest_version), argMax(volume, ingest_version) FROM stock_daily "
    "WHERE market = {mkt:String} AND date >= {d0:Date} AND date <= {d1:Date} "
    "AND symbol IN {syms:Array(String)} GROUP BY symbol, date ORDER BY symbol, date FORMAT TabSeparated"
)
SQL_VR = (
    "SELECT symbol, argMax(vol_ratio_5d, tuple(date, ingest_version)) FROM stock_daily_indicator "
    "WHERE market = {mkt:String} AND date >= {d0:Date} AND date <= {d1:Date} "
    "AND symbol IN {syms:Array(String)} GROUP BY symbol FORMAT TabSeparated"
)


def _finite(val: Any) -> float | None:
    if isinstance(val, bool) or val is None:
        return None
    try:
        num = float(val)
    except (TypeError, ValueError):
        return None
    return num if math.isfinite(num) else None


def _clamp(val: float, lo: float = 0.0, hi: float = 100.0) -> float:
    return max(lo, min(hi, val))


def _quantile(sorted_vals: list[float], q: float) -> float:
    if len(sorted_vals) <= 1:
        return sorted_vals[0] if sorted_vals else 0.0
    pos = _clamp(q, 0.0, 1.0) * (len(sorted_vals) - 1)
    lo = math.floor(pos)
    hi = min(lo + 1, len(sorted_vals) - 1)
    return sorted_vals[lo] * (1.0 - (pos - lo)) + sorted_vals[hi] * (pos - lo)


def winsorize(values: list[float], lower_pct: float = 0.01, upper_pct: float = 0.99) -> list[float]:
    """Clamp finite values to the ``[lower_pct, upper_pct]`` quantile bounds."""
    clean = sorted(v for v in values if math.isfinite(v))
    if len(clean) <= 1:
        return list(values)
    lo, hi = _quantile(clean, lower_pct), _quantile(clean, upper_pct)
    return [min(max(v, lo), hi) if math.isfinite(v) else v for v in values]


def percentile_ranks(
    values_by_key: dict[str, float | None], *, higher_is_better: bool = True,
    lower_pct: float = 0.01, upper_pct: float = 0.99,
) -> dict[str, float]:
    """Winsorize finite values and map cross-sectional average ranks to ``[0, 100]``."""
    keys: list[str] = []
    vals: list[float] = []
    for k, raw in values_by_key.items():
        if (num := _finite(raw)) is not None:
            keys.append(k)
            vals.append(num)
    if not keys:
        return {}
    if len(keys) == 1:
        return {keys[0]: 50.0}
    clipped = winsorize(vals, lower_pct=lower_pct, upper_pct=upper_pct)
    if max(clipped) == min(clipped):
        return {k: 50.0 for k in keys}
    pairs = sorted(zip(keys, clipped, strict=True), key=lambda kv: kv[1], reverse=not higher_is_better)
    n, out, i = len(pairs), {}, 0
    while i < n:
        j = i
        while j + 1 < n and pairs[j + 1][1] == pairs[i][1]:
            j += 1
        pct = round(((i + j) / 2.0) / (n - 1) * 100.0, 2)
        for idx in range(i, j + 1):
            out[pairs[idx][0]] = pct
        i = j + 1
    return out


def _mean_defined(scores: list[float | None], default: float = 50.0) -> float:
    valid = [s for s in scores if s is not None and math.isfinite(s)]
    return round(_clamp(sum(valid) / len(valid)), 2) if valid else default


def _group_percentile(
    values: dict[str, float | None], industries: dict[str, str], *, higher_is_better: bool = True,
) -> tuple[dict[str, float], dict[str, str]]:
    result = percentile_ranks(values, higher_is_better=higher_is_better)
    scope = {sym: "market" for sym in result}
    by_ind: dict[str, dict[str, float | None]] = {}
    for sym, val in values.items():
        if (ind := industries.get(sym, "")) and val is not None:
            by_ind.setdefault(ind, {})[sym] = val
    for group in by_ind.values():
        if len(group) >= MIN_INDUSTRY_PEERS:
            for sym, score in percentile_ranks(group, higher_is_better=higher_is_better).items():
                result[sym], scope[sym] = score, "industry"
    return result, scope


def compute_fundamental_dimension(meta_by_sym: dict[str, dict[str, Any]]) -> dict[str, tuple[float, dict[str, Any]]]:
    """Compute fundamental percentile score from ROE, PE_TTM, PB, market cap stability, and non-ST."""
    industries = {s: str(m.get("industry") or "").strip() for s, m in meta_by_sym.items()}
    roe_pos = {s: v for s, m in meta_by_sym.items() if (v := _finite(m.get("roe"))) is not None and v > 0}
    pe_pos = {s: v for s, m in meta_by_sym.items() if (v := _finite(m.get("pe_ttm"))) is not None and v > 0}
    pb_pos = {s: v for s, m in meta_by_sym.items() if (v := _finite(m.get("pb"))) is not None and v > 0}
    log_cap = {s: math.log10(v) for s, m in meta_by_sym.items()
               if (v := _finite(m.get("market_cap"))) is not None and v > 0}
    roe_pct, roe_sc = _group_percentile(roe_pos, industries, higher_is_better=True)
    pe_pct, pe_sc = _group_percentile(pe_pos, industries, higher_is_better=False)
    pb_pct, pb_sc = _group_percentile(pb_pos, industries, higher_is_better=False)
    cap_pct = percentile_ranks(log_cap, higher_is_better=True)
    out: dict[str, tuple[float, dict[str, Any]]] = {}
    for sym, m in meta_by_sym.items():
        roe_r, pe_r, pb_r = _finite(m.get("roe")), _finite(m.get("pe_ttm")), _finite(m.get("pb"))
        is_st = bool(m.get("is_st"))
        parts: list[float | None] = [
            roe_pct.get(sym) if (roe_r is not None and roe_r > 0) else (0.0 if roe_r is not None else None),
            pe_pct.get(sym) if (pe_r is not None and pe_r > 0) else (0.0 if pe_r is not None else None),
            pb_pct.get(sym) if (pb_r is not None and pb_r > 0) else (0.0 if pb_r is not None else None),
            cap_pct.get(sym), 0.0 if is_st else 100.0,
        ]
        scope = "industry" if "industry" in (roe_sc.get(sym), pe_sc.get(sym), pb_sc.get(sym)) else "market"
        out[sym] = (_mean_defined(parts), {
            "scope": scope, "roe": roe_r, "pe_ttm": pe_r, "pb": pb_r,
            "market_cap": _finite(m.get("market_cap")), "non_st": not is_st,
            "sub_scores": {"roe": parts[0], "pe_ttm": parts[1], "pb": parts[2],
                           "market_cap_stability": parts[3], "non_st": parts[4]},
        })
    return out


def compute_capital_dimension(
    symbols: list[str], fundflow_by_sym: dict[str, list[dict[str, Any]]],
    vol_ratio_map: dict[str, float | None], meta_by_sym: dict[str, dict[str, Any]],
) -> dict[str, tuple[float, dict[str, Any]]]:
    """Compute capital flow & liquidity score from 1/3/5d fundflow, vol_ratio_5d, and turnover_rate."""
    keys = ("net_1d", "net_3d", "net_5d", "pct_1d", "pct_3d", "pct_5d", "vol_ratio_5d", "turnover_rate")
    raw: dict[str, dict[str, float | None]] = {}
    series: dict[str, dict[str, float | None]] = {k: {} for k in keys}

    def _sum_n(vals: list[float | None], n: int) -> float | None:
        sub = [v for v in vals[:n] if v is not None]
        return round(sum(sub), 4) if sub else None

    for sym in symbols:
        hist = sorted(fundflow_by_sym.get(sym, []), key=lambda r: str(r["trade_date"]), reverse=True)[:5]
        nets = [_finite(r.get("main_net_inflow")) for r in hist]
        pcts = [_finite(r.get("main_inflow_pct")) for r in hist]
        vr = _finite(vol_ratio_map.get(sym)) or (_finite(hist[0].get("volume_ratio")) if hist else None)
        if vr is None:
            vr = _finite(meta_by_sym.get(sym, {}).get("volume_ratio"))
        tr = _finite(hist[0].get("turnover_rate")) if hist else None
        if tr is None:
            tr = _finite(meta_by_sym.get(sym, {}).get("turnover_rate"))
        item = {"net_1d": _sum_n(nets, 1), "net_3d": _sum_n(nets, 3), "net_5d": _sum_n(nets, 5),
                "pct_1d": _sum_n(pcts, 1), "pct_3d": _sum_n(pcts, 3), "pct_5d": _sum_n(pcts, 5),
                "vol_ratio_5d": vr, "turnover_rate": tr}
        raw[sym] = item
        for k in keys:
            series[k][sym] = item[k]
    pct_maps = {k: percentile_ranks(series[k], higher_is_better=True) for k in keys}
    return {sym: (_mean_defined([pct_maps[k].get(sym) for k in keys]),
                  {**raw[sym], "sub_scores": {k: pct_maps[k].get(sym) for k in keys}}) for sym in symbols}


def compute_news_dimension(
    symbols: list[str], events_by_sym: dict[str, list[dict[str, Any]]],
) -> dict[str, tuple[float, dict[str, Any]]]:
    """Compute rule-based news score over past 7 days starting from neutral baseline 50.0."""
    out: dict[str, tuple[float, dict[str, Any]]] = {}
    for sym in symbols:
        rows = sorted(events_by_sym.get(sym, []), key=lambda r: str(r["trade_date"]), reverse=True)
        pos = sum(int(r.get("positive_count") or 0) for r in rows)
        neg = sum(int(r.get("negative_count") or 0) for r in rows)
        neu = sum(int(r.get("neutral_count") or 0) for r in rows)
        total = sum(int(r.get("event_count") or 0) for r in rows)
        delta = round(pos * NEWS_POS_DELTA - neg * NEWS_NEG_DELTA, 2)
        citations: list[dict[str, str]] = []
        for r in rows:
            hl_raw = r.get("highlights_json")
            hl = json.loads(hl_raw) if isinstance(hl_raw, str) else (hl_raw or [])
            for item in hl:
                if len(citations) >= MAX_NEWS_CITATIONS:
                    break
                citations.append({"date": str(item.get("date") or r.get("trade_date") or ""),
                                  "title": str(item.get("title") or ""),
                                  "category": str(item.get("category") or "neutral")})
            if len(citations) >= MAX_NEWS_CITATIONS:
                break
        out[sym] = (round(_clamp(NEWS_BASELINE + delta), 2), {
            "baseline": NEWS_BASELINE, "delta": delta, "event_count": total,
            "positive_count": pos, "negative_count": neg, "neutral_count": neu, "citations": citations,
        })
    return out


def compute_behavior_metrics(symbol: str, bars: list[dict[str, Any]]) -> dict[str, float] | None:
    """Compute neutral 120d style profile metrics from ascending daily OHLCV bars."""
    ordered = sorted(bars, key=lambda b: str(b["date"]))[-BEHAVIOR_WINDOW_DAYS:]
    if len(ordered) < 2:
        return None
    closes, pcts, vols = ([float(b[k]) for b in ordered] for k in ("close", "pct_chg", "volume"))
    amps = [(float(b["high"]) - float(b["low"])) / base * 100.0 for b in ordered
            if (base := float(b["pre_close"]) if float(b["pre_close"]) > 0 else float(b["open"])) > 0]
    mean_pct = sum(pcts) / len(pcts)
    volatility = math.sqrt(sum((p - mean_pct) ** 2 for p in pcts) / len(pcts))
    peak, max_dd = closes[0], 0.0
    for c in closes:
        peak = max(peak, c)
        if peak > 0:
            max_dd = max(max_dd, (peak - c) / peak * 100.0)
    limit_thr = 19.8 if symbol.startswith(("688", "689", "300", "301")) else (
        29.8 if symbol.startswith(("43", "83", "87", "92")) else 9.8
    )
    mean_vol = sum(vols) / len(vols)
    vol_cv = math.sqrt(sum((v - mean_vol) ** 2 for v in vols) / len(vols)) / mean_vol if mean_vol > 0 else 0.0
    vol_stab = 1.0 / (1.0 + vol_cv) if mean_vol > 0 else 0.0
    return {
        "bars": float(len(ordered)), "volatility": round(volatility, 4), "max_drawdown": round(max_dd, 4),
        "avg_amplitude": round(sum(amps) / len(amps), 4) if amps else 0.0,
        "limit_up_days": float(sum(1 for p in pcts if p >= limit_thr)), "volume_stability": round(vol_stab, 4),
    }


def compute_behavior_dimension(
    symbols: list[str], bars_by_sym: dict[str, list[dict[str, Any]]],
) -> dict[str, tuple[float, dict[str, Any]]]:
    """Compute neutral style profile behavior score tagged ``nature: neutral_style_profile``."""
    metrics = {s: compute_behavior_metrics(s, bars_by_sym.get(s, [])) for s in symbols}
    m_keys = ("volatility", "max_drawdown", "avg_amplitude", "limit_up_days", "volume_stability")
    pct_maps = {k: percentile_ranks({s: m[k] for s, m in metrics.items() if m is not None},
                                    higher_is_better=(k in ("limit_up_days", "volume_stability"))) for k in m_keys}
    out: dict[str, tuple[float, dict[str, Any]]] = {}
    for sym in symbols:
        m = metrics[sym]
        if m is None:
            out[sym] = (50.0, {"nature": BEHAVIOR_NATURE, "bars": 0, "sub_scores": {}})
        else:
            sub = {k: pct_maps[k].get(sym) for k in m_keys}
            out[sym] = (_mean_defined(list(sub.values())), {"nature": BEHAVIOR_NATURE, **m, "sub_scores": sub})
    return out


def fetch_ck_behavior_and_vol_ratio(
    ck_url: str, market: str, symbols: list[str], score_date: str,
    *, chunk_size: int, allow_cluster: bool | None,
) -> tuple[dict[str, list[dict[str, Any]]], dict[str, float | None]]:
    """Fetch 120d ``stock_daily`` and latest ``vol_ratio_5d`` in symbol chunks using TSV."""
    d0 = (dt.date.fromisoformat(score_date) - dt.timedelta(days=BEHAVIOR_CALENDAR_LOOKBACK)).isoformat()
    bars_by_sym: dict[str, list[dict[str, Any]]] = {}
    vol_ratios: dict[str, float | None] = {}
    ck_u = os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
    ck_p = os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
    daily_cols = ("date", "open", "high", "low", "close", "pre_close", "pct_chg", "volume")
    step = max(chunk_size, 50)
    for i in range(0, len(symbols), step):
        syms_arr = "[" + ",".join(f"'{s}'" for s in symbols[i : i + step]) + "]"
        params = {"mkt": market, "d0": d0, "d1": score_date, "syms": syms_arr}
        raw_d = ck_post_text(ck_url, SQL_DAILY, params, user=ck_u, password=ck_p, allow_cluster=allow_cluster)
        for line in raw_d.splitlines():
            if len(p := line.split("\t")) >= 9:
                bars_by_sym.setdefault(p[0], []).append(dict(zip(daily_cols, p[1:9], strict=True)))
        raw_v = ck_post_text(ck_url, SQL_VR, params, user=ck_u, password=ck_p, allow_cluster=allow_cluster)
        for line in raw_v.splitlines():
            if len(p := line.split("\t")) >= 2:
                vol_ratios[p[0]] = _finite(p[1])
    return bars_by_sym, vol_ratios


def refresh_ai_cache(base_url: str, token: str, timeout: int = 5) -> bool:
    """Best-effort POST to ``/internal/v1/ai/cache/refresh`` with ``X-Internal-Token``."""
    parsed = urllib.parse.urlparse(base_url.strip())
    if parsed.scheme not in ("http", "https") or not parsed.hostname:
        print(f"WARN: invalid HQ_AI_INTERNAL_URL skipped: {base_url!r}", file=sys.stderr)
        return False
    url = f"{base_url.rstrip('/')}/internal/v1/ai/cache/refresh"
    req = urllib.request.Request(
        url, data=b"{}", method="POST",
        headers={"X-Internal-Token": token, "Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            resp.read()
        return True
    except Exception as exc:  # noqa: BLE001 best-effort cache refresh
        print(f"WARN: cache refresh failed ({url}): {exc}", file=sys.stderr)
        return False


def _load_pg_inputs(
    conn: Any, market: str, score_date: str, requested_symbols: list[str],
) -> tuple[dict[str, dict[str, Any]], dict[str, list[dict[str, Any]]], dict[str, list[dict[str, Any]]]]:
    sc, extra = (" AND symbol = ANY(%s)", (requested_symbols,)) if requested_symbols else ("", ())
    ev_since = (dt.date.fromisoformat(score_date) - dt.timedelta(days=6)).isoformat()
    ff_since = (dt.date.fromisoformat(score_date) - dt.timedelta(days=20)).isoformat()
    meta, ff, ev = {}, {}, {}
    m_cols = ("industry", "is_st", "roe", "pe_ttm", "pb", "market_cap", "turnover_rate", "volume_ratio")
    ff_cols = ("trade_date", "main_net_inflow", "main_inflow_pct", "turnover_rate", "volume_ratio")
    ev_cols = ("trade_date", "event_count", "positive_count", "negative_count", "neutral_count", "highlights_json")
    with conn.cursor() as cur:
        cur.execute(
            f"SELECT symbol, {', '.join(m_cols)} FROM symbol_meta WHERE market = %s AND status = 1{sc}",
            (market, *extra),
        )
        for r in cur.fetchall():
            meta[r[0]] = dict(zip(m_cols, r[1:9], strict=True))
        cur.execute(
            "SELECT symbol, trade_date::text, main_net_inflow, main_inflow_pct, turnover_rate, volume_ratio "
            f"FROM symbol_fundflow_daily WHERE market = %s AND trade_date >= %s AND trade_date <= %s{sc}",
            (market, ff_since, score_date, *extra),
        )
        for r in cur.fetchall():
            ff.setdefault(r[0], []).append(dict(zip(ff_cols, r[1:6], strict=True)))
        cur.execute(
            "SELECT symbol, trade_date::text, event_count, positive_count, negative_count, neutral_count, "
            f"highlights_json FROM symbol_event_daily WHERE market = %s AND trade_date >= %s AND trade_date <= %s{sc}",
            (market, ev_since, score_date, *extra),
        )
        for r in cur.fetchall():
            ev.setdefault(r[0], []).append(dict(zip(ev_cols, r[1:7], strict=True)))
    return meta, ff, ev


def build_score_records(
    market: str, score_date: str, meta_by_sym: dict[str, dict[str, Any]],
    fundflow_by_sym: dict[str, list[dict[str, Any]]], events_by_sym: dict[str, list[dict[str, Any]]],
    bars_by_sym: dict[str, list[dict[str, Any]]], vol_ratios: dict[str, float | None], ingest_version: int,
) -> tuple[list[dict[str, Any]], list[tuple[Any, ...]]]:
    """Build paired ClickHouse and PostgreSQL score rows with equal 25/25/25/25 weights."""
    symbols = sorted(meta_by_sym.keys())
    f_dim = compute_fundamental_dimension(meta_by_sym)
    c_dim = compute_capital_dimension(symbols, fundflow_by_sym, vol_ratios, meta_by_sym)
    n_dim = compute_news_dimension(symbols, events_by_sym)
    b_dim = compute_behavior_dimension(symbols, bars_by_sym)
    weights_json = json.dumps(DEFAULT_WEIGHTS, ensure_ascii=False)
    ck_rows, pg_rows = [], []
    for sym in symbols:
        (fs, ff), (cs, cf), (ns, nf), (bs, bf) = f_dim[sym], c_dim[sym], n_dim[sym], b_dim[sym]
        total = round((fs + cs + ns + bs) / 4.0, 2)
        factors_str = json.dumps({
            "score_date": score_date, "method": "winsorize_1_99_cross_sectional_percentile",
            "weights": DEFAULT_WEIGHTS, "disclaimer": SCORE_DISCLAIMER,
            "fundamental": ff, "capital": cf, "news": nf, "behavior": bf,
        }, ensure_ascii=False)
        ck_rows.append({"market": market, "symbol": sym, "date": score_date, "total_score": total,
                        "fundamental_score": fs, "capital_score": cs, "news_score": ns,
                        "behavior_score": bs, "factors_json": factors_str, "ingest_version": ingest_version})
        pg_rows.append((market, sym, score_date, total, fs, cs, ns, bs, weights_json, factors_str))
    return ck_rows, pg_rows


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Compute 4-dimension daily objective scores.")
    ap.add_argument("--market", default="A_SHARE")
    ap.add_argument("--date", default="", help="Score date YYYY-MM-DD (default: today Asia/Shanghai)")
    ap.add_argument("--symbols", default="", help="Comma-separated symbols (empty = full market)")
    ap.add_argument("--batch-size", type=int, default=250)
    ap.add_argument("--allow-cluster", action="store_true", help="Allow non-loopback ClickHouse host")
    ap.add_argument("--dry-run", action="store_true", help="Compute and print samples without writing")
    args = ap.parse_args(argv)
    score_date = args.date.strip() or dt.datetime.now(SHANGHAI_TZ).date().isoformat()
    requested = [s.strip() for s in args.symbols.split(",") if s.strip() and s.strip().isalnum()]
    ck_url = os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004")
    allow_cluster = True if args.allow_cluster else None
    step = max(args.batch_size, 50)
    conn = pg_connect(require_password=True)
    try:
        meta, ff, ev = _load_pg_inputs(conn, args.market, score_date, requested)
        bars, vr = fetch_ck_behavior_and_vol_ratio(
            ck_url, args.market, sorted(meta), score_date, chunk_size=step, allow_cluster=allow_cluster,
        ) if meta else ({}, {})
        ck_rows, pg_rows = build_score_records(
            args.market, score_date, meta, ff, ev, bars, vr, int(time.time() * 1000),
        )
        if not args.dry_run and ck_rows:
            for i in range(0, len(ck_rows), step):
                payload = "\n".join(json.dumps(r, ensure_ascii=False) for r in ck_rows[i : i + step]) + "\n"
                ck_insert_body(
                    ck_url, "INSERT INTO stock_daily_score FORMAT JSONEachRow",
                    payload, allow_cluster=allow_cluster,
                )
            with conn.cursor() as cur:
                for i in range(0, len(pg_rows), step):
                    cur.executemany(PG_UPSERT_SCORE_SQL, pg_rows[i : i + step])
            conn.commit()
    finally:
        conn.close()
    ai_url = os.environ.get("HQ_AI_INTERNAL_URL", "").strip()
    ai_tok = os.environ.get("INTERNAL_TOKEN", "").strip()
    refreshed = not args.dry_run and bool(ai_url and ai_tok) and refresh_ai_cache(ai_url, ai_tok)
    summary: dict[str, Any] = {
        "event": "daily_scores_summary", "market": args.market, "score_date": score_date,
        "dry_run": bool(args.dry_run), "symbols_scored": len(ck_rows),
        "rows_written": 0 if args.dry_run else len(ck_rows),
        "cache_refreshed": refreshed, "disclaimer": SCORE_DISCLAIMER,
    }
    if args.dry_run and ck_rows:
        summary["samples"] = ck_rows[:3]
    print(json.dumps(summary, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
