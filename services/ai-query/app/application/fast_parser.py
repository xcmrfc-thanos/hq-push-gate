"""L0 deterministic fast parser (<0.5ms, zero LLM calls) for common screener prompts.

Conservatively matches only when the ENTIRE prompt is cleanly covered by recognized
condition, filter, and sort clauses; any ambiguous/unrecognized tokens return ``None``
so the request falls through to Cache / LLM without silently dropping intent.
"""
from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import Any

from ..domain.condition import (
    AboveMa,
    AmountAbove,
    AmplitudeAbove,
    Condition,
    ConditionGroup,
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
    UnknownResult,
    VolRatioAbove,
    VolumeAbove,
    parse_condition,
    parse_filters,
)

_BOARD_MAP: dict[str, str] = {
    "主板": "MAIN",
    "创业板": "CHINEXT",
    "科创板": "STAR",
    "北交所": "BSE",
}

_BLOCKED_RE = re.compile(
    r"[?？]|什么|为什么|怎么|如何|解释|意思|预测|明天|后天|未来|会涨|会跌|"
    r"对比|比较|刚才|这批|上面|上一轮|最多|哪只|哪个|或者|还是|白马|龙头|走势|前景|新闻|公告|题材"
)

_APPEND_HINT_RE = re.compile(r"叠加|加上|再加上|再加|新增|并且加上")
_RESIDUAL_NOISE_RE = re.compile(
    r"(?:帮我找|帮我查|帮我选|帮我筛|筛选出?|选出|找出|查一下|看看|给我|请问|"
    r"今天|今日|当前|的股票|股票|标的|个股|的票|"
    r"并且|而且|同时|以及|另外|再把|叠加|加上|且|并|再|把|的|"
    r"[，,、;；。.\s])+"
)

_GT = r"(?:大于等于|大于|高于|超过|不低于|>=|≥|>)"
_LT = r"(?:小于等于|小于|低于|不超过|<=|≤|<)"
_NUM = r"(\d+(?:\.\d+)?)"
_SNUM = r"(-?\d+(?:\.\d+)?)"

_DESC_OPT = r"(?:从高到低|由高到低|降序)?"
_ASC_OPT = r"(?:从低到高|由低到高|升序)?"

# Sort patterns (checked first so "按PE排序" does not collide with filter/condition keywords).
_SORT_PATTERNS: tuple[tuple[re.Pattern[str], str], ...] = (
    (re.compile(rf"(?:按|以)\s*(?:综合评分|综合分)\s*{_DESC_OPT}(?:排序|排)"), "score_total_desc"),
    (
        re.compile(rf"(?:按|以)\s*(?:基本面评分|基本面分|基本面)\s*{_DESC_OPT}(?:排序|排)"),
        "score_fundamental_desc",
    ),
    (
        re.compile(rf"(?:按|以)\s*(?:资金面评分|资金面分|资金面)\s*{_DESC_OPT}(?:排序|排)"),
        "score_capital_desc",
    ),
    (
        re.compile(rf"(?:按|以)\s*(?:消息面评分|消息面分|消息面)\s*{_DESC_OPT}(?:排序|排)"),
        "score_news_desc",
    ),
    (
        re.compile(rf"(?:按|以)\s*(?:盘面行为评分|盘面行为|股性评分|股性分|股性)\s*{_DESC_OPT}(?:排序|排)"),
        "score_behavior_desc",
    ),
    (re.compile(r"(?:按|以)\s*(?:市盈率|PE)\s*(?:从高到低|由高到低|降序)(?:排序|排)?", re.I), "pe_desc"),
    (re.compile(rf"(?:按|以)\s*(?:市盈率|PE)\s*{_ASC_OPT}(?:排序|排)", re.I), "pe_asc"),
    (re.compile(rf"(?:按|以)\s*ROE\s*{_DESC_OPT}(?:排序|排)", re.I), "roe_desc"),
    (re.compile(r"(?:按|以)\s*(?:总市值|市值)\s*(?:从低到高|由低到高|升序)(?:排序|排)?"), "market_cap_asc"),
    (re.compile(rf"(?:按|以)\s*(?:总市值|市值)\s*{_DESC_OPT}(?:排序|排)"), "market_cap_desc"),
    (re.compile(rf"(?:按|以)\s*成交额\s*{_DESC_OPT}(?:排序|排)"), "amount_desc"),
    (re.compile(rf"(?:按|以)\s*成交量\s*{_DESC_OPT}(?:排序|排)"), "volume_desc"),
    (re.compile(rf"(?:按|以)\s*换手率\s*{_DESC_OPT}(?:排序|排)"), "turnover_desc"),
    (re.compile(rf"(?:按|以)\s*主力净流入\s*{_DESC_OPT}(?:排序|排)"), "main_inflow_desc"),
    (re.compile(rf"(?:按|以)\s*量比\s*{_DESC_OPT}(?:排序|排)"), "vol_ratio_desc"),
    (re.compile(rf"(?:按|以)\s*RSI\s*{_ASC_OPT}(?:排序|排)", re.I), "rsi_asc"),
    (re.compile(rf"(?:按|以)\s*振幅\s*{_DESC_OPT}(?:排序|排)"), "amplitude_desc"),
    (re.compile(r"(?:按|以)\s*(?:涨幅|涨跌幅)\s*(?:从低到高|由低到高|升序)(?:排序|排)?"), "pct_asc"),
    (re.compile(r"(?:按|以)\s*跌幅\s*(?:排序|排)"), "pct_asc"),
    (re.compile(rf"(?:按|以)\s*(?:涨幅|涨跌幅)\s*{_DESC_OPT}(?:排序|排)"), "pct_desc"),
    (re.compile(r"(?:按|以)\s*(?:股价|价格)\s*(?:从低到高|由低到高|升序)(?:排序|排)?"), "last_asc"),
    (re.compile(rf"(?:按|以)\s*(?:股价|价格)\s*{_DESC_OPT}(?:排序|排)"), "last_desc"),
)

# Filter patterns.
_EXCLUDE_ST_RE = re.compile(r"(?:排除|去掉|剔除|不要|过滤掉?)\s*(?:\*?ST(?:/\*?ST)?)", re.I)
_BOARDS_RE = re.compile(
    r"(?:只要|仅看|只看|限定|仅限)?(?:主板|创业板|科创板|北交所)(?:(?:\s*[/、和及与]\s*)(?:主板|创业板|科创板|北交所))*"
)
_BOARD_TOKEN_RE = re.compile(r"主板|创业板|科创板|北交所")
_SCORE_TOTAL_RE = re.compile(rf"(?:综合评分|综合分)\s*{_GT}\s*{_NUM}\s*分?")
_SCORE_FUND_RE = re.compile(rf"(?:基本面评分|基本面分|基本面)\s*{_GT}\s*{_NUM}\s*分?")
_SCORE_CAP_RE = re.compile(rf"(?:资金面评分|资金面分|资金面)\s*{_GT}\s*{_NUM}\s*分?")
_SCORE_NEWS_RE = re.compile(rf"(?:消息面评分|消息面分|消息面)\s*{_GT}\s*{_NUM}\s*分?")
_SCORE_BEH_RE = re.compile(rf"(?:盘面行为评分|盘面行为分|盘面行为|股性评分|股性分|股性)\s*{_GT}\s*{_NUM}\s*分?")
_PE_MAX_RE = re.compile(rf"(?:PE|市盈率)\s*{_LT}\s*{_NUM}", re.I)
_PE_MIN_RE = re.compile(rf"(?:PE|市盈率)\s*{_GT}\s*{_NUM}", re.I)
_PB_MAX_RE = re.compile(rf"(?:PB|市净率)\s*{_LT}\s*{_NUM}", re.I)
_ROE_MIN_RE = re.compile(rf"ROE\s*{_GT}\s*{_NUM}\s*%?", re.I)
_MCAP_MIN_RE = re.compile(rf"(?:总市值|市值)\s*{_GT}\s*{_NUM}\s*亿(?:元)?")
_MCAP_MAX_RE = re.compile(rf"(?:总市值|市值)\s*{_LT}\s*{_NUM}\s*亿(?:元)?")
_TURNOVER_MIN_RE = re.compile(rf"换手率\s*{_GT}\s*{_NUM}\s*%")
_INFLOW_MIN_RE = re.compile(rf"主力净流入\s*{_GT}\s*{_NUM}\s*(亿|万)(?:元)?")

# Condition patterns (ordered specific-first).
_LIMIT_UP_20_RE = re.compile(r"20\s*cm\s*涨停", re.I)
_LIMIT_UP_RE = re.compile(r"涨停")
_MA_BULL_RE = re.compile(r"均线多头(?:排列)?")
_MACD_GOLDEN_RE = re.compile(r"MACD\s*金叉", re.I)
_MACD_DEATH_RE = re.compile(r"MACD\s*死叉", re.I)
_NEW_HIGH_RE = re.compile(r"创\s*(20|60)\s*日新高")
_CONSEC_UP_RE = re.compile(r"(?:连涨|连续上涨)\s*(\d+)\s*天")
_CONSEC_DOWN_RE = re.compile(r"(?:连跌|连续下跌)\s*(\d+)\s*天")
_ABOVE_MA_RE = re.compile(r"(?:站上|突破)\s*(5|10|20|60)\s*日均线")
_RSI_BELOW_RE = re.compile(rf"RSI(?:14)?\s*{_LT}\s*{_NUM}", re.I)
_RSI_ABOVE_RE = re.compile(rf"RSI(?:14)?\s*{_GT}\s*{_NUM}", re.I)
_VOL_RATIO_RE = re.compile(rf"(?:5日)?量比\s*{_GT}\s*{_NUM}\s*倍?")
_AMPLITUDE_RE = re.compile(rf"振幅\s*{_GT}\s*{_NUM}\s*%")
_PCT_RANGE_RE = re.compile(rf"(?:涨幅|涨跌幅)在\s*{_SNUM}\s*%?\s*(?:到|至|-|~)\s*{_SNUM}\s*%?(?:之间)?")
_PCT_UP_RE = re.compile(rf"涨幅\s*{_GT}\s*{_NUM}\s*(?:%|个点)")
_PCT_DOWN_RE = re.compile(rf"跌幅\s*{_GT}\s*{_NUM}\s*(?:%|个点)")
_AMOUNT_ABOVE_RE = re.compile(rf"成交额\s*{_GT}\s*{_NUM}\s*(亿|万)?(?:元)?")
_VOLUME_ABOVE_RE = re.compile(rf"成交量\s*{_GT}\s*{_NUM}\s*(亿|万)?\s*(股|手)")
_PRICE_RANGE_RE = re.compile(rf"(?:股价|价格)在\s*{_NUM}\s*(?:到|至|-|~)\s*{_NUM}\s*元?(?:之间)?")
_PRICE_ABOVE_RE = re.compile(rf"(?:股价|价格)\s*{_GT}\s*{_NUM}\s*元?")
_PRICE_BELOW_RE = re.compile(rf"(?:股价|价格)\s*{_LT}\s*{_NUM}\s*元?")


@dataclass(frozen=True)
class FastParseResult:
    """Deterministic parse outcome from L0 fast parser."""

    condition: Condition | ConditionGroup | None = None
    filters: dict[str, Any] = field(default_factory=dict)
    sort_by: str | None = None
    append_condition: bool = False


def _scale_amount(val: float, unit: str | None) -> float:
    if unit == "亿":
        return val * 1e8
    if unit == "万":
        return val * 1e4
    return val


def _consume(text: str, pattern: re.Pattern[str]) -> tuple[str, list[re.Match[str]]]:
    matches = list(pattern.finditer(text))
    if not matches:
        return text, []
    return pattern.sub(" ", text), matches


def fast_parse(question: str) -> FastParseResult | None:
    """Deterministically parse a single or combined screener prompt; return None on any ambiguity."""
    q = (question or "").strip()
    if not q or len(q) > 300 or _BLOCKED_RE.search(q):
        return None

    append_hint = bool(_APPEND_HINT_RE.search(q))
    rem = q
    sort_by: str | None = None
    filters: dict[str, Any] = {}
    conds: list[Condition] = []

    # 1. Extract sort clause (at most one).
    for pat, sort_val in _SORT_PATTERNS:
        rem, ms = _consume(rem, pat)
        if ms:
            if sort_by is not None and sort_by != sort_val:
                return None
            sort_by = sort_val

    # 2. Extract filter clauses.
    rem, ms = _consume(rem, _EXCLUDE_ST_RE)
    if ms:
        filters["exclude_st"] = True

    rem, ms = _consume(rem, _BOARDS_RE)
    if ms:
        boards: list[str] = []
        for m in ms:
            for tok in _BOARD_TOKEN_RE.findall(m.group(0)):
                code = _BOARD_MAP[tok]
                if code not in boards:
                    boards.append(code)
        if boards:
            filters["boards"] = boards

    for pat, key in (
        (_SCORE_TOTAL_RE, "score_total_min"),
        (_SCORE_FUND_RE, "score_fundamental_min"),
        (_SCORE_CAP_RE, "score_capital_min"),
        (_SCORE_NEWS_RE, "score_news_min"),
        (_SCORE_BEH_RE, "score_behavior_min"),
        (_PE_MAX_RE, "pe_max"),
        (_PE_MIN_RE, "pe_min"),
        (_PB_MAX_RE, "pb_max"),
        (_ROE_MIN_RE, "roe_min"),
        (_TURNOVER_MIN_RE, "turnover_min"),
    ):
        rem, ms = _consume(rem, pat)
        if ms:
            filters[key] = float(ms[-1].group(1))

    rem, ms = _consume(rem, _MCAP_MIN_RE)
    if ms:
        filters["market_cap_min"] = float(ms[-1].group(1)) * 1e8
    rem, ms = _consume(rem, _MCAP_MAX_RE)
    if ms:
        filters["market_cap_max"] = float(ms[-1].group(1)) * 1e8
    rem, ms = _consume(rem, _INFLOW_MIN_RE)
    if ms:
        filters["main_inflow_min"] = _scale_amount(float(ms[-1].group(1)), ms[-1].group(2))

    # 3. Extract condition clauses (validate via Pydantic to reject out-of-range thresholds).
    try:
        rem, ms = _consume(rem, _LIMIT_UP_20_RE)
        if ms:
            conds.append(LimitUp(threshold=19.8))
        rem, ms = _consume(rem, _LIMIT_UP_RE)
        if ms:
            conds.append(LimitUp())
        rem, ms = _consume(rem, _MA_BULL_RE)
        if ms:
            conds.append(MaBull())
        rem, ms = _consume(rem, _MACD_GOLDEN_RE)
        if ms:
            conds.append(MacdGolden())
        rem, ms = _consume(rem, _MACD_DEATH_RE)
        if ms:
            conds.append(MacdDeath())
        rem, ms = _consume(rem, _NEW_HIGH_RE)
        for m in ms:
            conds.append(NewHigh(period=int(m.group(1))))  # type: ignore[arg-type]
        rem, ms = _consume(rem, _CONSEC_UP_RE)
        for m in ms:
            conds.append(ConsecUp(days=int(m.group(1))))
        rem, ms = _consume(rem, _CONSEC_DOWN_RE)
        for m in ms:
            conds.append(ConsecDown(days=int(m.group(1))))
        rem, ms = _consume(rem, _ABOVE_MA_RE)
        for m in ms:
            conds.append(AboveMa(period=int(m.group(1))))  # type: ignore[arg-type]
        rem, ms = _consume(rem, _RSI_BELOW_RE)
        for m in ms:
            conds.append(RsiBelow(threshold=float(m.group(1))))
        rem, ms = _consume(rem, _RSI_ABOVE_RE)
        for m in ms:
            conds.append(RsiAbove(threshold=float(m.group(1))))
        rem, ms = _consume(rem, _VOL_RATIO_RE)
        for m in ms:
            conds.append(VolRatioAbove(threshold=float(m.group(1))))
        rem, ms = _consume(rem, _AMPLITUDE_RE)
        for m in ms:
            conds.append(AmplitudeAbove(threshold=float(m.group(1))))
        rem, ms = _consume(rem, _PCT_RANGE_RE)
        for m in ms:
            conds.append(PctRange(low_pct=float(m.group(1)), high_pct=float(m.group(2))))
        rem, ms = _consume(rem, _PCT_UP_RE)
        for m in ms:
            conds.append(PctChange(threshold=float(m.group(1)), direction="up"))
        rem, ms = _consume(rem, _PCT_DOWN_RE)
        for m in ms:
            conds.append(PctChange(threshold=float(m.group(1)), direction="down"))
        rem, ms = _consume(rem, _AMOUNT_ABOVE_RE)
        for m in ms:
            conds.append(AmountAbove(threshold=_scale_amount(float(m.group(1)), m.group(2))))
        rem, ms = _consume(rem, _VOLUME_ABOVE_RE)
        for m in ms:
            qty = _scale_amount(float(m.group(1)), m.group(2))
            if m.group(3) == "手":
                qty *= 100.0
            conds.append(VolumeAbove(threshold=qty))
        rem, ms = _consume(rem, _PRICE_RANGE_RE)
        for m in ms:
            conds.append(PriceRange(low=float(m.group(1)), high=float(m.group(2))))
        rem, ms = _consume(rem, _PRICE_ABOVE_RE)
        for m in ms:
            conds.append(PriceAbove(threshold=float(m.group(1))))
        rem, ms = _consume(rem, _PRICE_BELOW_RE)
        for m in ms:
            conds.append(PriceBelow(threshold=float(m.group(1))))

        if filters:
            validated_f = parse_filters(filters)
            filters = validated_f.model_dump(exclude_none=True) if validated_f else {}
    except ValueError:
        return None

    # 4. Require ZERO leftover unrecognized text so nothing is silently dropped.
    leftover = _RESIDUAL_NOISE_RE.sub("", rem).strip()
    if leftover:
        return None
    if not conds and not filters and sort_by is None:
        return None
    if len(conds) > 10:
        return None

    condition: Condition | ConditionGroup | None = None
    if len(conds) == 1:
        condition = conds[0]
    elif len(conds) > 1:
        condition = ConditionGroup(all=list(conds))

    return FastParseResult(
        condition=condition,
        filters=filters,
        sort_by=sort_by,
        append_condition=append_hint,
    )


def fast_parse_query(question: str) -> Condition | ConditionGroup | None:
    """Fast-parse a single-turn condition prompt (returns None if filters/sort are present)."""
    res = fast_parse(question)
    if res is None or res.condition is None or res.filters or res.sort_by is not None:
        return None
    return res.condition


def fast_parse_chat(
    question: str,
    *,
    prev_condition: dict[str, Any] | None = None,
    prev_filters: dict[str, Any] | None = None,
    prev_sort_by: str = "pct_desc",
) -> dict[str, Any] | None:
    """Fast-parse a multi-turn chat refinement step merging with previous state."""
    res = fast_parse(question)
    if res is None:
        return None

    merged_filters = dict(prev_filters or {})
    merged_filters.update(res.filters)
    sort_by = res.sort_by or prev_sort_by

    cond_obj: Condition | ConditionGroup
    if res.condition is not None:
        if res.append_condition and prev_condition is not None:
            parsed_prev = parse_condition(prev_condition)
            if isinstance(parsed_prev, UnknownResult):
                cond_obj = res.condition
            else:
                prev_items = (
                    list(parsed_prev.all)
                    if isinstance(parsed_prev, ConditionGroup) and parsed_prev.all is not None
                    else [parsed_prev]
                )
                new_items = (
                    list(res.condition.all)
                    if isinstance(res.condition, ConditionGroup) and res.condition.all is not None
                    else [res.condition]
                )
                combined = prev_items + new_items
                if len(combined) > 10:
                    return None
                cond_obj = ConditionGroup(all=combined)
        else:
            cond_obj = res.condition
    elif prev_condition is not None:
        parsed_prev = parse_condition(prev_condition)
        if isinstance(parsed_prev, UnknownResult):
            cond_obj = PriceAbove(threshold=0.01)
        else:
            cond_obj = parsed_prev
    else:
        cond_obj = PriceAbove(threshold=0.01)

    change_parts: list[str] = []
    if res.condition is not None:
        change_parts.append("已叠加筛选条件" if res.append_condition and prev_condition else "已更新筛选条件")
    if res.filters:
        change_parts.append("已更新过滤项")
    if res.sort_by:
        change_parts.append(f"已按 {res.sort_by} 排序")

    return {
        "condition": cond_obj,
        "filters": parse_filters(merged_filters),
        "sort_by": sort_by,
        "changes": "，".join(change_parts) or "已更新筛选",
    }
