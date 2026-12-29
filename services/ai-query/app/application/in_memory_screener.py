"""In-memory stock screener evaluating all 20 conditions, 19 filters, 4D weights, and 21 sorts.

Operates directly on immutable ``StockRow`` lists from ``MarketSnapshotStore`` (lock-free),
and formats ``hit_reason`` strictly for the final ``[:limit]`` slice.
"""
from __future__ import annotations

import math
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
    ScoreWeights,
    ScreenFilters,
    VolRatioAbove,
    VolumeAbove,
    VolumeBelow,
)
from ..domain.hit_reason import DEFAULT_HIT_REASON_FORMATTER, HitReasonFormatter
from ..infrastructure.ck_compiler import MARKET_WHITELIST, MAX_SCREEN_LIMIT, SORT_WHITELIST
from ..infrastructure.market_snapshot import MarketSnapshotStore, StockRow

SCORE_SORT_OPTIONS = frozenset(
    {
        "score_total_desc",
        "score_fundamental_desc",
        "score_capital_desc",
        "score_news_desc",
        "score_behavior_desc",
    }
)

FUNDAMENTAL_SORT_OPTIONS = frozenset(
    {
        "pe_asc",
        "pe_desc",
        "market_cap_desc",
        "market_cap_asc",
        "turnover_desc",
        "main_inflow_desc",
        "roe_desc",
    }
)

ALL_SORT_WHITELIST = frozenset(SORT_WHITELIST) | FUNDAMENTAL_SORT_OPTIONS | SCORE_SORT_OPTIONS


def compute_weighted_score(row: StockRow, weights: ScoreWeights | None) -> float | None:
    """Compute effective 4D total score using optional custom weights (auto-normalized)."""
    if weights is None:
        return row.score_total
    if (
        row.score_fundamental is None
        and row.score_capital is None
        and row.score_news is None
        and row.score_behavior is None
    ):
        return None
    wf = weights.fundamental if math.isfinite(weights.fundamental) and weights.fundamental > 0 else 0.0
    wc = weights.capital if math.isfinite(weights.capital) and weights.capital > 0 else 0.0
    wn = weights.news if math.isfinite(weights.news) and weights.news > 0 else 0.0
    wb = weights.behavior if math.isfinite(weights.behavior) and weights.behavior > 0 else 0.0
    total_w = wf + wc + wn + wb
    if total_w <= 0:
        return 0.0
    weighted = (
        (row.score_fundamental or 0.0) * wf
        + (row.score_capital or 0.0) * wc
        + (row.score_news or 0.0) * wn
        + (row.score_behavior or 0.0) * wb
    ) / total_w
    return round(weighted, 2)


def eval_condition(cond: ConditionNode, row: StockRow) -> bool:
    """Evaluate any validated ``ConditionNode`` (all 20 types + ``ConditionGroup``) on ``row``."""
    if isinstance(cond, ConditionGroup):
        if cond.all is not None:
            return all(eval_condition(c, row) for c in cond.all)
        return any(eval_condition(c, row) for c in (cond.any or ()))

    if isinstance(cond, PriceAbove):
        return row.last > cond.threshold
    if isinstance(cond, PriceBelow):
        return row.last < cond.threshold
    if isinstance(cond, PriceRange):
        return cond.low <= row.last <= cond.high
    if isinstance(cond, PctChange):
        if row.pre_close <= 0 and row.pct == 0.0:
            return False
        pct = (row.last - row.pre_close) / row.pre_close * 100.0 if row.pre_close > 0 else row.pct
        if cond.direction == "up":
            return pct >= cond.threshold
        if cond.direction == "down":
            return pct <= -cond.threshold
        return abs(pct) >= cond.threshold
    if isinstance(cond, VolumeAbove):
        return row.volume > cond.threshold
    if isinstance(cond, VolumeBelow):
        return row.volume < cond.threshold
    if isinstance(cond, PctRange):
        if row.pre_close <= 0 and row.pct == 0.0:
            return False
        pct = (row.last - row.pre_close) / row.pre_close * 100.0 if row.pre_close > 0 else row.pct
        return cond.low_pct <= pct <= cond.high_pct
    if isinstance(cond, AmountAbove):
        return row.amount > cond.threshold
    if isinstance(cond, MaBull):
        return row.ma_bull == 1
    if isinstance(cond, MacdGolden):
        return row.macd_cross == 1
    if isinstance(cond, MacdDeath):
        return row.macd_cross == -1
    if isinstance(cond, RsiBelow):
        return 0.0 < row.rsi14 <= cond.threshold
    if isinstance(cond, RsiAbove):
        return row.rsi14 >= cond.threshold
    if isinstance(cond, NewHigh):
        return (row.is_new_high_60d == 1) if cond.period == 60 else (row.is_new_high_20d == 1)
    if isinstance(cond, ConsecUp):
        return row.consec_up_days >= cond.days
    if isinstance(cond, ConsecDown):
        return row.consec_down_days >= cond.days
    if isinstance(cond, AboveMa):
        ma_val = (
            row.ma5
            if cond.period == 5
            else row.ma10
            if cond.period == 10
            else row.ma20
            if cond.period == 20
            else row.ma60
        )
        close_val = row.ind_close if row.ind_close > 0 else row.last
        return ma_val > 0 and close_val >= ma_val
    if isinstance(cond, VolRatioAbove):
        return row.vol_ratio_5d >= cond.threshold
    if isinstance(cond, AmplitudeAbove):
        return row.amplitude >= cond.threshold
    if isinstance(cond, LimitUp):
        if row.pre_close <= 0 and row.pct == 0.0:
            return False
        pct = (row.last - row.pre_close) / row.pre_close * 100.0 if row.pre_close > 0 else row.pct
        return pct >= cond.threshold
    raise ValueError(f"unsupported condition node: {type(cond).__name__}")


def _matches_filters(
    row: StockRow,
    filters: ScreenFilters,
    eff_total: float | None,
    *,
    boards_set: frozenset[str] | None,
    industries_lc: tuple[str, ...] | None,
    concepts_lc: tuple[str, ...] | None,
) -> bool:
    if filters.exclude_st and row.is_st:
        return False
    if boards_set is not None and row.market_board not in boards_set:
        return False
    if industries_lc is not None:
        ind_lc = row.industry.lower()
        brd_lc = row.board.lower()
        if not any(tok in ind_lc or tok in brd_lc for tok in industries_lc):
            return False
    if concepts_lc is not None:
        con_lc = row.concepts.lower()
        ind_lc = row.industry.lower()
        brd_lc = row.board.lower()
        if not any(tok in con_lc or tok in ind_lc or tok in brd_lc for tok in concepts_lc):
            return False
    if filters.pe_min is not None and (row.pe_ttm is None or row.pe_ttm < filters.pe_min):
        return False
    if filters.pe_max is not None and (row.pe_ttm is None or row.pe_ttm <= 0 or row.pe_ttm > filters.pe_max):
        return False
    if filters.pb_max is not None and (row.pb is None or row.pb <= 0 or row.pb > filters.pb_max):
        return False
    if filters.market_cap_min is not None and (row.market_cap is None or row.market_cap < filters.market_cap_min):
        return False
    if filters.market_cap_max is not None and (row.market_cap is None or row.market_cap > filters.market_cap_max):
        return False
    if filters.turnover_min is not None and (row.turnover_rate is None or row.turnover_rate < filters.turnover_min):
        return False
    if filters.vol_ratio_min is not None and (row.volume_ratio is None or row.volume_ratio < filters.vol_ratio_min):
        return False
    if filters.main_inflow_min is not None and (
        row.main_net_inflow is None or row.main_net_inflow < filters.main_inflow_min
    ):
        return False
    if filters.main_inflow_pct_min is not None and (
        row.main_inflow_pct is None or row.main_inflow_pct < filters.main_inflow_pct_min
    ):
        return False
    if filters.roe_min is not None and (row.roe is None or row.roe < filters.roe_min):
        return False
    if filters.score_total_min is not None and (eff_total is None or eff_total < filters.score_total_min):
        return False
    if filters.score_fundamental_min is not None and (
        row.score_fundamental is None or row.score_fundamental < filters.score_fundamental_min
    ):
        return False
    if filters.score_capital_min is not None and (
        row.score_capital is None or row.score_capital < filters.score_capital_min
    ):
        return False
    if filters.score_news_min is not None and (
        row.score_news is None or row.score_news < filters.score_news_min
    ):
        return False
    if filters.score_behavior_min is not None and (
        row.score_behavior is None or row.score_behavior < filters.score_behavior_min
    ):
        return False
    return True


def _nullable_sort_key(val: float | None, reverse: bool, last_price: float) -> tuple[int, float, float]:
    if val is None or not math.isfinite(val):
        return (1, 0.0, -last_price)
    return (0, -val if reverse else val, -last_price)


def _sort_key_for(sort_by: str):
    if sort_by == "pct_desc":
        return lambda item: (0, -item[0].pct, -item[0].last)
    if sort_by == "pct_asc":
        return lambda item: (0, item[0].pct, -item[0].last)
    if sort_by == "amount_desc":
        return lambda item: (0, -item[0].amount, -item[0].last)
    if sort_by == "volume_desc":
        return lambda item: (0, -item[0].volume, -item[0].last)
    if sort_by == "last_desc":
        return lambda item: (0, -item[0].last, 0.0)
    if sort_by == "last_asc":
        return lambda item: (0, item[0].last, 0.0)
    if sort_by == "amplitude_desc":
        return lambda item: (0, -item[0].amplitude, -item[0].last)
    if sort_by == "vol_ratio_desc":
        return lambda item: (0, -item[0].vol_ratio_5d, -item[0].last)
    if sort_by == "rsi_asc":
        return lambda item: (0, item[0].rsi14, -item[0].last)
    if sort_by == "pe_asc":
        return lambda item: _nullable_sort_key(item[0].pe_ttm, False, item[0].last)
    if sort_by == "pe_desc":
        return lambda item: _nullable_sort_key(item[0].pe_ttm, True, item[0].last)
    if sort_by == "market_cap_desc":
        return lambda item: _nullable_sort_key(item[0].market_cap, True, item[0].last)
    if sort_by == "market_cap_asc":
        return lambda item: _nullable_sort_key(item[0].market_cap, False, item[0].last)
    if sort_by == "turnover_desc":
        return lambda item: _nullable_sort_key(item[0].turnover_rate, True, item[0].last)
    if sort_by == "main_inflow_desc":
        return lambda item: _nullable_sort_key(item[0].main_net_inflow, True, item[0].last)
    if sort_by == "roe_desc":
        return lambda item: _nullable_sort_key(item[0].roe, True, item[0].last)
    if sort_by == "score_total_desc":
        return lambda item: _nullable_sort_key(item[1], True, item[0].last)
    if sort_by == "score_fundamental_desc":
        return lambda item: _nullable_sort_key(item[0].score_fundamental, True, item[0].last)
    if sort_by == "score_capital_desc":
        return lambda item: _nullable_sort_key(item[0].score_capital, True, item[0].last)
    if sort_by == "score_news_desc":
        return lambda item: _nullable_sort_key(item[0].score_news, True, item[0].last)
    if sort_by == "score_behavior_desc":
        return lambda item: _nullable_sort_key(item[0].score_behavior, True, item[0].last)
    raise ValueError(f"unsupported sort_by: {sort_by}")


class InMemoryScreener:
    """Fast sub-millisecond screener backed by ``MarketSnapshotStore``."""

    def __init__(
        self,
        store: MarketSnapshotStore,
        formatter: HitReasonFormatter | None = None,
    ) -> None:
        self._store = store
        self._formatter = formatter or DEFAULT_HIT_REASON_FORMATTER

    def has_market(self, market: str) -> bool:
        return self._store.has_market(market)

    def screen(
        self,
        cond: ConditionNode,
        *,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        filters: ScreenFilters | None = None,
        score_weights: ScoreWeights | None = None,
    ) -> list[dict[str, Any]]:
        """Screen immutable rows, sort, slice to ``[:limit]``, then format ``hit_reason``."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        if sort_by not in ALL_SORT_WHITELIST:
            raise ValueError(f"unsupported sort_by: {sort_by}")

        rows = self._store.get_market(market)
        if not rows:
            return []

        clamped_limit = min(max(int(limit), 1), MAX_SCREEN_LIMIT)
        has_filters = filters is not None and not filters.is_empty()
        boards_set = frozenset(filters.boards) if (has_filters and filters and filters.boards) else None
        industries_lc = (
            tuple(x.lower() for x in filters.industries)
            if (has_filters and filters and filters.industries)
            else None
        )
        concepts_lc = (
            tuple(x.lower() for x in filters.concepts)
            if (has_filters and filters and filters.concepts)
            else None
        )
        need_weighted = score_weights is not None

        matched: list[tuple[StockRow, float | None]] = []
        for row in rows:
            eff_total = compute_weighted_score(row, score_weights) if need_weighted else row.score_total
            if has_filters and filters is not None:
                if not _matches_filters(
                    row,
                    filters,
                    eff_total,
                    boards_set=boards_set,
                    industries_lc=industries_lc,
                    concepts_lc=concepts_lc,
                ):
                    continue
            if not eval_condition(cond, row):
                continue
            matched.append((row, eff_total))

        matched.sort(key=_sort_key_for(sort_by))
        top = matched[:clamped_limit]

        # Format hit_reason strictly for the final [:limit] slice.
        out: list[dict[str, Any]] = []
        for row, eff_total in top:
            d = row.to_screen_dict(score_total_override=eff_total)
            d["hit_reason"] = self._formatter.format(cond, d)
            out.append(d)
        return out
