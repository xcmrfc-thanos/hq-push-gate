"""Parameterized ClickHouse SQL compilers for stock screening and frequency previews.

Security contract (docs/architecture/03-data-and-contracts.md):
- Condition types come strictly from the validated domain model whitelist.
- All numeric thresholds and symbol lists are bound via ClickHouse ``{name:Type}`` parameters.
- No user-controlled text is ever interpolated into SQL.
"""
from __future__ import annotations

import time
from collections.abc import Callable
from itertools import count
from typing import Any

from ..domain.condition import (
    AboveMa,
    AmountAbove,
    AmplitudeAbove,
    ConditionGroup,
    ConditionNode,
    ConsecDown,
    ConsecUp,
    LimitUp,
    MaBull,
    MacdDeath,
    MacdGolden,
    NewHigh,
    PctChange,
    PctRange,
    PriceAbove,
    PriceBelow,
    PriceRange,
    RsiAbove,
    RsiBelow,
    VolRatioAbove,
    VolumeAbove,
    VolumeBelow,
    has_indicator_condition,
)

SORT_WHITELIST: dict[str, str] = {
    "pct_desc": "pct DESC, last_price DESC",
    "pct_asc": "pct ASC, last_price DESC",
    "amount_desc": "amount DESC, last_price DESC",
    "volume_desc": "volume DESC, last_price DESC",
    "last_desc": "last_price DESC",
    "last_asc": "last_price ASC",
    "amplitude_desc": "amplitude DESC, last_price DESC",
    "vol_ratio_desc": "vol_ratio_5d DESC, last_price DESC",
    "rsi_asc": "rsi14 ASC, last_price DESC",
}

_INDICATOR_SORTS = frozenset({"vol_ratio_desc", "rsi_asc"})
_MA_COL_MAP: dict[int, str] = {5: "ma5", 10: "ma10", 20: "ma20", 60: "ma60"}

MARKET_WHITELIST = frozenset({"A_SHARE", "HK", "US", "CRYPTO"})
SNAPSHOT_TABLE = "stock_snapshot_latest"
DEFAULT_LOOKBACK_DAYS = 7
INDICATOR_LOOKBACK_DAYS = 30
MAX_SCREEN_LIMIT = 6000

_NodeVisitor = Callable[[Any, dict[str, str], count], str]


def _bind(params: dict[str, str], seq: count, template: str, value: float | int) -> str:
    """Bind a numeric value under a unique sequential parameter name."""
    name = f"p{next(seq)}"
    params[name] = str(value) if isinstance(value, int) else repr(value)
    return template.replace("{p:", "{" + name + ":")


def _bind_range(
    params: dict[str, str], seq: count, lo: float, hi: float, template: str
) -> str:
    name = f"p{next(seq)}"
    params[f"{name}lo"] = repr(lo)
    params[f"{name}hi"] = repr(hi)
    return template.format(lo=f"{{{name}lo:Float64}}", hi=f"{{{name}hi:Float64}}")


def _safe_symbol_array(symbols: list[str]) -> str:
    safe_syms = [s for s in symbols if s and s.replace(".", "").replace("-", "").isalnum()]
    return "[" + ",".join(f"'{s}'" for s in safe_syms) + "]"


class _BaseConditionCompiler:
    """Visitor-style compiler dispatching ConditionNode subclasses to SQL fragments."""

    def __init__(self, visitors: dict[type[Any], _NodeVisitor]) -> None:
        self._visitors = visitors

    def compile_node(self, cond: ConditionNode, params: dict[str, str], seq: count) -> str:
        """Compile a condition tree into a parameterized ClickHouse boolean expression."""
        if isinstance(cond, ConditionGroup):
            children = cond.all if cond.all is not None else (cond.any or [])
            joiner = " AND " if cond.all is not None else " OR "
            return "(" + joiner.join(self.compile_node(c, params, seq) for c in children) + ")"
        visitor = self._visitors.get(type(cond))
        if visitor is None:
            raise ValueError(f"unsupported condition node: {type(cond).__name__}")
        return visitor(cond, params, seq)


class ClickHouseSQLCompiler(_BaseConditionCompiler):
    """Compile live snapshot (+ optional daily indicator join) screening queries."""

    def __init__(self, lookback_days: int = DEFAULT_LOOKBACK_DAYS) -> None:
        self.lookback_days = max(0, lookback_days)
        pct = "(last_price - pre_close) / pre_close * 100.0"
        super().__init__(
            {
                PriceAbove: lambda c, p, s: _bind(p, s, "last_price > {p:Float64}", c.threshold),
                PriceBelow: lambda c, p, s: _bind(p, s, "last_price < {p:Float64}", c.threshold),
                PriceRange: lambda c, p, s: _bind_range(
                    p, s, c.low, c.high, "last_price >= {lo} AND last_price <= {hi}"
                ),
                PctChange: lambda c, p, s: self._visit_pct_change(c, p, s, pct),
                VolumeAbove: lambda c, p, s: _bind(p, s, "volume > {p:Float64}", c.threshold),
                VolumeBelow: lambda c, p, s: _bind(p, s, "volume < {p:Float64}", c.threshold),
                PctRange: lambda c, p, s: _bind_range(
                    p, s, c.low_pct, c.high_pct, f"pre_close > 0 AND {pct} >= {{lo}} AND {pct} <= {{hi}}"
                ),
                AmountAbove: lambda c, p, s: _bind(p, s, "amount > {p:Float64}", c.threshold),
                MaBull: lambda _c, _p, _s: "ind_ma_bull = 1",
                MacdGolden: lambda _c, _p, _s: "ind_macd_cross = 1",
                MacdDeath: lambda _c, _p, _s: "ind_macd_cross = -1",
                RsiBelow: lambda c, p, s: _bind(p, s, "ind_rsi14 > 0 AND ind_rsi14 <= {p:Float64}", c.threshold),
                RsiAbove: lambda c, p, s: _bind(p, s, "ind_rsi14 >= {p:Float64}", c.threshold),
                NewHigh: lambda c, _p, _s: "ind_new_high_60d = 1" if c.period == 60 else "ind_new_high_20d = 1",
                ConsecUp: lambda c, p, s: _bind(p, s, "ind_consec_up >= {p:UInt16}", c.days),
                ConsecDown: lambda c, p, s: _bind(p, s, "consec_down_days >= {p:UInt16}", c.days),
                AboveMa: lambda c, _p, _s: f"{_MA_COL_MAP[c.period]} > 0 AND close >= {_MA_COL_MAP[c.period]}",
                VolRatioAbove: lambda c, p, s: _bind(p, s, "vol_ratio_5d >= {p:Float64}", c.threshold),
                AmplitudeAbove: lambda c, p, s: _bind(p, s, "amplitude >= {p:Float64}", c.threshold),
                LimitUp: lambda c, p, s: _bind(p, s, "pre_close > 0 AND pct >= {p:Float64}", c.threshold),
            }
        )

    @staticmethod
    def _visit_pct_change(cond: PctChange, params: dict[str, str], seq: count, pct_expr: str) -> str:
        if cond.direction == "up":
            return _bind(params, seq, f"pre_close > 0 AND {pct_expr} >= {{p:Float64}}", cond.threshold)
        if cond.direction == "down":
            return _bind(params, seq, f"pre_close > 0 AND {pct_expr} <= -{{p:Float64}}", cond.threshold)
        return _bind(params, seq, f"pre_close > 0 AND abs({pct_expr}) >= {{p:Float64}}", cond.threshold)

    def compile_query(
        self,
        cond: ConditionNode,
        *,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        now_ms: int | None = None,
        allowed_symbols: list[str] | None = None,
    ) -> tuple[str, dict[str, str]]:
        """Compile a full parameterized screening SELECT query against ClickHouse."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        order_clause = SORT_WHITELIST.get(sort_by)
        if order_clause is None:
            raise ValueError(f"unsupported sort_by: {sort_by}")

        clamped_limit = min(max(int(limit), 1), MAX_SCREEN_LIMIT)
        params: dict[str, str] = {"mkt": market, "lim": str(clamped_limit)}
        where_parts = ["market = {mkt:String}"]
        if self.lookback_days > 0:
            cur_ms = now_ms if now_ms is not None else int(time.time() * 1000)
            params["since_ms"] = str(cur_ms - self.lookback_days * 86_400_000)
            where_parts.append("ts_ms >= {since_ms:Int64}")
        if allowed_symbols is not None:
            params["syms"] = _safe_symbol_array(allowed_symbols)
            where_parts.append("symbol IN {syms:Array(String)}")

        predicate = self.compile_node(cond, params, count())
        where_sql = " AND ".join(where_parts)
        use_indicator = has_indicator_condition(cond) or sort_by in _INDICATOR_SORTS
        if not use_indicator:
            sql = f"""
SELECT symbol,
       argMax(last_price, (ts_ms, ingest_version)) AS last_price,
       argMax(pre_close, (ts_ms, ingest_version))  AS pre_close,
       if(argMax(pre_close, (ts_ms, ingest_version)) > 0,
          (argMax(last_price, (ts_ms, ingest_version)) - argMax(pre_close, (ts_ms, ingest_version)))
          / argMax(pre_close, (ts_ms, ingest_version)) * 100.0,
          0.0) AS pct,
       argMax(volume, (ts_ms, ingest_version))     AS volume,
       argMax(amount, (ts_ms, ingest_version))     AS amount,
       argMax(amplitude, (ts_ms, ingest_version))  AS amplitude
FROM {SNAPSHOT_TABLE}
WHERE {where_sql}
GROUP BY symbol
HAVING {predicate}
ORDER BY {order_clause}
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
            return sql, params

        params["ind_days"] = str(INDICATOR_LOOKBACK_DAYS)
        sql = f"""
SELECT s.symbol AS symbol,
       s.last_price AS last_price,
       s.pre_close AS pre_close,
       s.pct AS pct,
       s.volume AS volume,
       s.amount AS amount,
       s.amplitude AS amplitude,
       coalesce(i.ind_ma_bull, 0) AS ind_ma_bull,
       coalesce(i.ind_macd_cross, 0) AS ind_macd_cross,
       coalesce(i.ind_rsi14, 0.0) AS ind_rsi14,
       coalesce(i.ind_new_high_20d, 0) AS ind_new_high_20d,
       coalesce(i.ind_new_high_60d, 0) AS ind_new_high_60d,
       coalesce(i.ind_consec_up, 0) AS ind_consec_up,
       coalesce(i.ind_rsi14, 0.0) AS rsi14,
       coalesce(i.vol_ratio_5d, 0.0) AS vol_ratio_5d,
       coalesce(i.ind_consec_up, 0) AS consec_up_days,
       coalesce(i.consec_down_days, 0) AS consec_down_days,
       coalesce(i.ma5, 0.0) AS ma5,
       coalesce(i.ma10, 0.0) AS ma10,
       coalesce(i.ma20, 0.0) AS ma20,
       coalesce(i.ma60, 0.0) AS ma60,
       coalesce(i.ind_close, 0.0) AS close
FROM (
  SELECT symbol,
         argMax(last_price, (ts_ms, ingest_version)) AS last_price,
         argMax(pre_close, (ts_ms, ingest_version))  AS pre_close,
         if(argMax(pre_close, (ts_ms, ingest_version)) > 0,
            (argMax(last_price, (ts_ms, ingest_version)) - argMax(pre_close, (ts_ms, ingest_version)))
            / argMax(pre_close, (ts_ms, ingest_version)) * 100.0,
            0.0) AS pct,
         argMax(volume, (ts_ms, ingest_version))     AS volume,
         argMax(amount, (ts_ms, ingest_version))     AS amount,
         argMax(amplitude, (ts_ms, ingest_version))  AS amplitude
  FROM {SNAPSHOT_TABLE}
  WHERE {where_sql}
  GROUP BY symbol
) AS s
LEFT JOIN (
  SELECT symbol,
         argMax(close, (date, ingest_version)) AS ind_close,
         argMax(ma5, (date, ingest_version)) AS ma5,
         argMax(ma10, (date, ingest_version)) AS ma10,
         argMax(ma20, (date, ingest_version)) AS ma20,
         argMax(ma60, (date, ingest_version)) AS ma60,
         argMax(ma_bull, (date, ingest_version)) AS ind_ma_bull,
         argMax(macd_cross, (date, ingest_version)) AS ind_macd_cross,
         argMax(rsi14, (date, ingest_version)) AS ind_rsi14,
         argMax(vol_ratio_5d, (date, ingest_version)) AS vol_ratio_5d,
         argMax(is_new_high_20d, (date, ingest_version)) AS ind_new_high_20d,
         argMax(is_new_high_60d, (date, ingest_version)) AS ind_new_high_60d,
         argMax(consec_up_days, (date, ingest_version)) AS ind_consec_up,
         argMax(consec_down_days, (date, ingest_version)) AS consec_down_days
  FROM stock_daily_indicator
  WHERE market = {{mkt:String}}
    AND date >= today() - {{ind_days:UInt16}}
  GROUP BY symbol
) AS i ON s.symbol = i.symbol
WHERE {predicate}
ORDER BY {order_clause}
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
        return sql, params


class FrequencySQLCompiler(_BaseConditionCompiler):
    """Compile daily hit-frequency preview queries against ``stock_daily_indicator``."""

    def __init__(self) -> None:
        super().__init__(
            {
                PriceAbove: lambda c, p, s: _bind(p, s, "close > {p:Float64}", c.threshold),
                PriceBelow: lambda c, p, s: _bind(p, s, "close < {p:Float64}", c.threshold),
                PriceRange: lambda c, p, s: _bind_range(
                    p, s, c.low, c.high, "close >= {lo} AND close <= {hi}"
                ),
                PctChange: self._visit_pct_change,
                VolumeAbove: lambda c, p, s: _bind(p, s, "volume > {p:Float64}", c.threshold),
                VolumeBelow: lambda c, p, s: _bind(p, s, "volume < {p:Float64}", c.threshold),
                PctRange: lambda c, p, s: _bind_range(
                    p, s, c.low_pct, c.high_pct, "pct_chg >= {lo} AND pct_chg <= {hi}"
                ),
                AmountAbove: lambda c, p, s: _bind(p, s, "amount > {p:Float64}", c.threshold),
                AmplitudeAbove: lambda c, p, s: _bind(p, s, "abs(pct_chg) >= {p:Float64}", c.threshold),
                LimitUp: lambda c, p, s: _bind(p, s, "pct_chg >= {p:Float64}", c.threshold),
                MaBull: lambda _c, _p, _s: "ma_bull = 1",
                MacdGolden: lambda _c, _p, _s: "macd_cross = 1",
                MacdDeath: lambda _c, _p, _s: "macd_cross = -1",
                RsiBelow: lambda c, p, s: _bind(p, s, "rsi14 > 0 AND rsi14 <= {p:Float64}", c.threshold),
                RsiAbove: lambda c, p, s: _bind(p, s, "rsi14 >= {p:Float64}", c.threshold),
                NewHigh: lambda c, _p, _s: "is_new_high_60d = 1" if c.period == 60 else "is_new_high_20d = 1",
                ConsecUp: lambda c, p, s: _bind(p, s, "consec_up_days >= {p:UInt16}", c.days),
                ConsecDown: lambda c, p, s: _bind(p, s, "consec_down_days >= {p:UInt16}", c.days),
                AboveMa: lambda c, _p, _s: f"{_MA_COL_MAP[c.period]} > 0 AND close >= {_MA_COL_MAP[c.period]}",
                VolRatioAbove: lambda c, p, s: _bind(p, s, "vol_ratio_5d >= {p:Float64}", c.threshold),
            }
        )

    @staticmethod
    def _visit_pct_change(cond: PctChange, params: dict[str, str], seq: count) -> str:
        if cond.direction == "up":
            return _bind(params, seq, "pct_chg >= {p:Float64}", cond.threshold)
        if cond.direction == "down":
            return _bind(params, seq, "pct_chg <= -{p:Float64}", cond.threshold)
        return _bind(params, seq, "abs(pct_chg) >= {p:Float64}", cond.threshold)

    def compile_query(
        self,
        cond: ConditionNode,
        *,
        market: str = "A_SHARE",
        days: int = 30,
        allowed_symbols: list[str] | None = None,
    ) -> tuple[str, dict[str, str]]:
        """Compile a daily hit-count aggregation query."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        clamped_days = max(1, min(int(days), 120))
        params: dict[str, str] = {
            "mkt": market,
            "ind_days": str(max(clamped_days * 2, clamped_days + 7)),
            "lim": str(clamped_days),
        }
        where_parts = ["market = {mkt:String}", "date >= today() - {ind_days:UInt16}"]
        if allowed_symbols is not None:
            params["syms"] = _safe_symbol_array(allowed_symbols)
            where_parts.append("symbol IN {syms:Array(String)}")
        predicate = self.compile_node(cond, params, count())
        sql = f"""
SELECT toString(date) AS date, count() AS hits
FROM (
  SELECT date,
         symbol,
         argMax(close, ingest_version) AS close,
         argMax(pct_chg, ingest_version) AS pct_chg,
         argMax(volume, ingest_version) AS volume,
         argMax(amount, ingest_version) AS amount,
         argMax(ma5, ingest_version) AS ma5,
         argMax(ma10, ingest_version) AS ma10,
         argMax(ma20, ingest_version) AS ma20,
         argMax(ma60, ingest_version) AS ma60,
         argMax(ma_bull, ingest_version) AS ma_bull,
         argMax(macd_cross, ingest_version) AS macd_cross,
         argMax(rsi14, ingest_version) AS rsi14,
         argMax(vol_ratio_5d, ingest_version) AS vol_ratio_5d,
         argMax(is_new_high_20d, ingest_version) AS is_new_high_20d,
         argMax(is_new_high_60d, ingest_version) AS is_new_high_60d,
         argMax(consec_up_days, ingest_version) AS consec_up_days,
         argMax(consec_down_days, ingest_version) AS consec_down_days
  FROM stock_daily_indicator
  WHERE {' AND '.join(where_parts)}
  GROUP BY date, symbol
)
WHERE {predicate}
GROUP BY date
ORDER BY date DESC
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
        return sql, params
