"""Deterministic objective summary builder for stock screening results."""
from __future__ import annotations

from collections import Counter
from typing import Any

from ..domain.condition import ScreenFilters

DISCLAIMER = "以上统计仅基于当前筛选结果客观汇总，不构成任何投资建议。"


def _fmt_amount(v: float) -> str:
    if v >= 1e8:
        return f"{v / 1e8:.2f}亿元"
    if v >= 1e4:
        return f"{v / 1e4:.1f}万元"
    return f"{v:.0f}元"


def build_screen_summary(rows: list[dict[str, Any]], filters: ScreenFilters | None = None) -> dict[str, Any]:
    total = len(rows)
    if total == 0:
        return {
            "total": 0,
            "avg_pct": 0.0,
            "up_count": 0,
            "down_count": 0,
            "total_amount": 0.0,
            "top_gainer": None,
            "top_industries": [],
            "highlights": ["当前条件未匹配到标的，可尝试放宽阈值或过滤条件。"],
            "disclaimer": DISCLAIMER,
        }

    pcts = [float(r.get("pct", 0.0)) for r in rows]
    amounts = [float(r.get("amount", 0.0)) for r in rows]
    avg_pct = round(sum(pcts) / total, 2)
    up_count = sum(1 for p in pcts if p > 0)
    down_count = sum(1 for p in pcts if p < 0)
    total_amount = round(sum(amounts), 2)

    top_row = max(rows, key=lambda r: float(r.get("pct", -999.0)))
    top_gainer = {
        "symbol": str(top_row.get("symbol", "")),
        "name": str(top_row.get("name", "")),
        "pct": float(top_row.get("pct", 0.0)),
    }

    buckets = Counter()
    for r in rows:
        ind = str(r.get("industry") or r.get("board") or "").strip()
        if ind:
            buckets[ind] += 1
    top_industries = [{"name": k, "count": v} for k, v in buckets.most_common(3)]

    highlights = [
        f"共筛出 {total} 只标的，上涨 {up_count} 只 / 下跌 {down_count} 只，平均涨跌幅 {avg_pct:+.2f}%。",
    ]
    if total_amount > 0:
        highlights.append(f"命中标的累计成交额 {_fmt_amount(total_amount)}。")
    if top_gainer["symbol"]:
        label = f"{top_gainer['name']}({top_gainer['symbol']})" if top_gainer["name"] else top_gainer["symbol"]
        highlights.append(f"涨幅居前：{label}（{top_gainer['pct']:+.2f}%）。")
    if top_industries:
        dist = "、".join(f"{x['name']}({x['count']})" for x in top_industries)
        highlights.append(f"行业分布集中于：{dist}。")
    if filters and not filters.is_empty():
        tags = []
        if filters.exclude_st:
            tags.append("排除ST")
        if filters.boards:
            tags.append("板块:" + "/".join(filters.boards))
        if filters.industries:
            tags.append("行业:" + "/".join(filters.industries))
        if filters.concepts:
            tags.append("概念:" + "/".join(filters.concepts))
        if filters.main_inflow_min is not None:
            tags.append(f"主力净流入>={_fmt_amount(filters.main_inflow_min)}")
        if filters.main_inflow_pct_min is not None:
            tags.append(f"主力占比>={filters.main_inflow_pct_min:g}%")
        if filters.roe_min is not None:
            tags.append(f"ROE>={filters.roe_min:g}%")
        if filters.score_total_min is not None:
            tags.append(f"综合评分>={filters.score_total_min:g}")
        if filters.score_fundamental_min is not None:
            tags.append(f"基本面评分>={filters.score_fundamental_min:g}")
        if filters.score_capital_min is not None:
            tags.append(f"资金面评分>={filters.score_capital_min:g}")
        if filters.score_news_min is not None:
            tags.append(f"消息面评分>={filters.score_news_min:g}")
        if filters.score_behavior_min is not None:
            tags.append(f"盘面行为评分>={filters.score_behavior_min:g}")
        if tags:
            highlights.append("已叠加过滤：" + "，".join(tags) + "。")

    return {
        "total": total,
        "avg_pct": avg_pct,
        "up_count": up_count,
        "down_count": down_count,
        "total_amount": total_amount,
        "top_gainer": top_gainer,
        "top_industries": top_industries,
        "highlights": highlights,
        "disclaimer": DISCLAIMER,
    }
