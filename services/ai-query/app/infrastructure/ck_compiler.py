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
_FREQ_COLUMN_ORDER: tuple[str, ...] = (
    "close",
    "pct_chg",
    "volume",
    "amount",
    "ma5",
    "ma10",
    "ma20",
    "ma60",
    "ma_bull",
    "macd_cross",
    "rsi14",
    "vol_ratio_5d",
    "is_new_high_20d",
    "is_new_high_60d",
    "consec_up_days",
    "consec_down_days",
)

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


def _collect_freq_columns(cond: ConditionNode, out: set[str]) -> None:
    if isinstance(cond, ConditionGroup):
        children = cond.all if cond.all is not None else (cond.any or [])
        for child in children:
            _collect_freq_columns(child, out)
        return
    if isinstance(cond, (PriceAbove, PriceBelow, PriceRange)):
        out.add("close")
    elif isinstance(cond, (PctChange, PctRange, AmplitudeAbove, LimitUp)):
        out.add("pct_chg")
    elif isinstance(cond, (VolumeAbove, VolumeBelow)):
        out.add("volume")
    elif isinstance(cond, AmountAbove):
        out.add("amount")
    elif isinstance(cond, MaBull):
        out.add("ma_bull")
    elif isinstance(cond, (MacdGolden, MacdDeath)):
        out.add("macd_cross")
    elif isinstance(cond, (RsiBelow, RsiAbove)):
        out.add("rsi14")
    elif isinstance(cond, NewHigh):
        out.add("is_new_high_60d" if cond.period == 60 else "is_new_high_20d")
    elif isinstance(cond, ConsecUp):
        out.add("consec_up_days")
    elif isinstance(cond, ConsecDown):
        out.add("consec_down_days")
    elif isinstance(cond, AboveMa):
        out.add("close")
        out.add(_MA_COL_MAP[cond.period])
    elif isinstance(cond, VolRatioAbove):
        out.add("vol_ratio_5d")


def referenced_frequency_columns(cond: ConditionNode) -> list[str]:
    """Return ordered list of ``stock_daily_indicator`` columns referenced by ``cond``."""
    cols: set[str] = set()
    _collect_freq_columns(cond, cols)
    ordered = [c for c in _FREQ_COLUMN_ORDER if c in cols]
    return ordered or ["close"]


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
                RsiBelow: lambda c, p, s: _bind(p, s, "rsi14 > 0 AND rsi14 <= {p:Float64}", c.threshold),
                RsiAbove: lambda c, p, s: _bind(p, s, "rsi14 >= {p:Float64}", c.threshold),
                NewHigh: lambda c, _p, _s: "ind_new_high_60d = 1" if c.period == 60 else "ind_new_high_20d = 1",
                ConsecUp: lambda c, p, s: _bind(p, s, "consec_up_days >= {p:UInt16}", c.days),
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
WITH argMax((last_price, pre_close, volume, amount, amplitude), (ts_ms, ingest_version)) AS _snap
SELECT symbol,
       _snap.1 AS last_price,
       _snap.2 AS pre_close,
       if(_snap.2 > 0, (_snap.1 - _snap.2) / _snap.2 * 100.0, 0.0) AS pct,
       _snap.3 AS volume,
       _snap.4 AS amount,
       _snap.5 AS amplitude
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
        ind_where_parts = [
            "market = {mkt:String}",
            "date >= today() - {ind_days:UInt16}",
        ]
        if allowed_symbols is not None:
            ind_where_parts.append("symbol IN {syms:Array(String)}")
        ind_where_sql = " AND ".join(ind_where_parts)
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
       coalesce(i.ind_new_high_20d, 0) AS ind_new_high_20d,
       coalesce(i.ind_new_high_60d, 0) AS ind_new_high_60d,
       coalesce(i.rsi14, 0.0) AS rsi14,
       coalesce(i.vol_ratio_5d, 0.0) AS vol_ratio_5d,
       coalesce(i.consec_up_days, 0) AS consec_up_days,
       coalesce(i.consec_down_days, 0) AS consec_down_days,
       coalesce(i.ma5, 0.0) AS ma5,
       coalesce(i.ma10, 0.0) AS ma10,
       coalesce(i.ma20, 0.0) AS ma20,
       coalesce(i.ma60, 0.0) AS ma60,
       coalesce(i.ind_close, 0.0) AS close
FROM (
  WITH argMax((last_price, pre_close, volume, amount, amplitude), (ts_ms, ingest_version)) AS _snap
  SELECT symbol,
         _snap.1 AS last_price,
         _snap.2 AS pre_close,
         if(_snap.2 > 0, (_snap.1 - _snap.2) / _snap.2 * 100.0, 0.0) AS pct,
         _snap.3 AS volume,
         _snap.4 AS amount,
         _snap.5 AS amplitude
  FROM {SNAPSHOT_TABLE}
  WHERE {where_sql}
  GROUP BY symbol
) AS s
LEFT JOIN (
  WITH argMax(
    (close, ma5, ma10, ma20, ma60, ma_bull, macd_cross, rsi14, vol_ratio_5d,
     is_new_high_20d, is_new_high_60d, consec_up_days, consec_down_days),
    (date, ingest_version)
  ) AS _ind
  SELECT symbol,
         _ind.1 AS ind_close,
         _ind.2 AS ma5,
         _ind.3 AS ma10,
         _ind.4 AS ma20,
         _ind.5 AS ma60,
         _ind.6 AS ind_ma_bull,
         _ind.7 AS ind_macd_cross,
         _ind.8 AS rsi14,
         _ind.9 AS vol_ratio_5d,
         _ind.10 AS ind_new_high_20d,
         _ind.11 AS ind_new_high_60d,
         _ind.12 AS consec_up_days,
         _ind.13 AS consec_down_days
  FROM stock_daily_indicator
  WHERE {ind_where_sql}
  GROUP BY symbol
) AS i ON s.symbol = i.symbol
WHERE {predicate}
ORDER BY {order_clause}
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
        return sql, params


class FrequencySQLCompiler(_BaseConditionCompiler):
    """Compile daily hit-frequency preview queries projecting only referenced columns."""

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
        """Compile a daily hit-count aggregation query projecting only referenced columns."""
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
        cols = referenced_frequency_columns(cond)
        if len(cols) == 1:
            col = cols[0]
            inner_select = (
                f"  SELECT date,\n"
                f"         symbol,\n"
                f"         argMax({col}, ingest_version) AS {col}\n"
            )
        else:
            tuple_expr = ", ".join(cols)
            proj_lines = ",\n".join(f"         _f.{idx} AS {c}" for idx, c in enumerate(cols, start=1))
            inner_select = (
                f"  WITH argMax(({tuple_expr}), ingest_version) AS _f\n"
                f"  SELECT date,\n"
                f"         symbol,\n"
                f"{proj_lines}\n"
            )
        sql = f"""
SELECT toString(date) AS date, count() AS hits
FROM (
{inner_select}  FROM stock_daily_indicator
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
