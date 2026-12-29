"""Human-readable hit reason formatter for stock screening condition trees."""
from __future__ import annotations

from collections.abc import Callable
from typing import Any

from .condition import (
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
)

_RowFormatter = Callable[[Any, dict[str, Any]], str]


class HitReasonFormatter:
    """Visitor-style formatter translating a validated ConditionNode into a hit reason."""

    def __init__(self) -> None:
        self._handlers: dict[type[Any], _RowFormatter] = {
            PriceAbove: lambda c, r: f"last {r['last']} > {c.threshold}",
            PriceBelow: lambda c, r: f"last {r['last']} < {c.threshold}",
            PriceRange: lambda c, r: f"{c.low} <= {r['last']} <= {c.high}",
            PctChange: self._fmt_pct_change,
            VolumeAbove: lambda c, r: f"volume {r['volume']:.0f} > {c.threshold:.0f}",
            VolumeBelow: lambda c, r: f"volume {r['volume']:.0f} < {c.threshold:.0f}",
            PctRange: lambda c, r: f"{c.low_pct}% <= pct <= {c.high_pct}%",
            AmountAbove: lambda c, r: f"amount {r.get('amount', 0):.0f} > {c.threshold:.0f}",
            MaBull: lambda _c, _r: "均线多头排列",
            MacdGolden: lambda _c, _r: "MACD金叉",
            MacdDeath: lambda _c, _r: "MACD死叉",
            RsiBelow: lambda c, _r: f"RSI14 <= {c.threshold}",
            RsiAbove: lambda c, _r: f"RSI14 >= {c.threshold}",
            NewHigh: lambda c, _r: f"创{c.period}日新高",
            ConsecUp: lambda c, _r: f"连涨 >= {c.days} 天",
            ConsecDown: lambda c, _r: f"连跌 >= {c.days} 天",
            AboveMa: lambda c, _r: f"站上{c.period}日均线",
            VolRatioAbove: lambda c, _r: f"5日放量 >= {c.threshold}倍",
            AmplitudeAbove: lambda c, _r: f"振幅 >= {c.threshold}%",
            LimitUp: lambda c, _r: f"涨停(>= {c.threshold}%)",
        }

    def format(self, cond: ConditionNode, row: dict[str, Any]) -> str:
        """Return a concise explanation of why ``row`` matched ``cond``."""
        if isinstance(cond, ConditionGroup):
            children = cond.all if cond.all is not None else (cond.any or [])
            joiner = " AND " if cond.all is not None else " OR "
            return joiner.join(self.format(child, row) for child in children)
        handler = self._handlers.get(type(cond))
        return handler(cond, row) if handler is not None else ""

    @staticmethod
    def _fmt_pct_change(cond: PctChange, _row: dict[str, Any]) -> str:
        if cond.direction in (None, "both"):
            return f"abs(pct) >= {cond.threshold}%"
        if cond.direction == "down":
            return f"pct <= -{cond.threshold}%"
        return f"pct >= {cond.threshold}%"


DEFAULT_HIT_REASON_FORMATTER = HitReasonFormatter()


def format_hit_reason(cond: ConditionNode, row: dict[str, Any]) -> str:
    """Format a hit reason using the default formatter instance."""
    return DEFAULT_HIT_REASON_FORMATTER.format(cond, row)
