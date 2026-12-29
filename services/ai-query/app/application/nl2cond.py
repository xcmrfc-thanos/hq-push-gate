"""Facade service orchestrating NL-to-condition parsing, live screening, and multi-turn chat."""
from __future__ import annotations

import json
from typing import Any

from ..domain.condition import (
    Condition,
    ConditionGroup,
    ScreenFilters,
    UnknownResult,
    _extract_json,
    parse_condition,
    parse_filters,
    to_json,
)
from ..infrastructure.ck_compiler import MARKET_WHITELIST
from .followup import AIChatPrevSummary, finalize_unknown, sanitize_prev_summary
from .prompts import CHAT_SYSTEM_PROMPT, SYSTEM_PROMPT
from .query_pipeline import (
    EXTENDED_SORT_WHITELIST,
    FUNDAMENTAL_SORT_OPTIONS,
    CacheStep,
    EnrichStep,
    GuardRailStep,
    NL2CondStep,
    QueryContext,
    QueryPipeline,
    ScreenStep,
    SummaryStep,
    UnknownCondition,
)

__all__ = [
    "AIQueryService",
    "CHAT_SYSTEM_PROMPT",
    "EXTENDED_SORT_WHITELIST",
    "FUNDAMENTAL_SORT_OPTIONS",
    "SYSTEM_PROMPT",
    "UnknownCondition",
    "sanitize_prev_summary",
]


class AIQueryService:
    """High-level application facade delegating screening workflows to ``QueryPipeline``."""

    def __init__(
        self,
        llm: Any,
        ck: Any,
        cache: Any,
        fewshots: Any = None,
        symbol_meta: Any = None,
    ) -> None:
        self.llm = llm
        self.ck = ck
        self.cache = cache
        self.fewshots = fewshots
        self.symbol_meta = symbol_meta
        self._pipeline = QueryPipeline(
            [
                GuardRailStep(),
                CacheStep(cache),
                NL2CondStep(llm, cache, fewshots),
                ScreenStep(ck, symbol_meta),
                EnrichStep(symbol_meta),
                SummaryStep(),
            ]
        )

    async def parse_only(self, question: str, client_ip: str | None = None) -> dict[str, Any]:
        """Parse natural language into a validated condition without querying ClickHouse."""
        ctx = QueryContext(question=question, client_ip=client_ip, parse_only=True)
        await self._pipeline.run(ctx)
        if isinstance(ctx.condition, UnknownResult):
            return {
                "condition": {"type": "UNKNOWN", "mode": ctx.condition.mode},
                "explain": ctx.condition.explain,
                "condition_version": 2,
                "cached": ctx.cached,
            }
        assert ctx.condition is not None
        return {
            "condition": json.loads(to_json(ctx.condition)),
            "condition_version": 2,
            "cached": ctx.cached,
        }

    async def screen(
        self,
        cond: Condition | ConditionGroup,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        filters: ScreenFilters | None = None,
    ) -> dict[str, Any]:
        """Execute a validated condition directly against ClickHouse and enrich metadata."""
        ctx = QueryContext(
            condition=cond,
            market=market,
            limit=limit,
            sort_by=sort_by,
            filters=filters,
            skip_parse=True,
            include_summary=True,
        )
        await self._pipeline.run(ctx)
        payload: dict[str, Any] = {
            "condition": json.loads(to_json(cond)),
            "symbols": ctx.rows,
            "sort_by": sort_by,
            "market": market,
            "summary": ctx.summary,
            "condition_version": 2,
        }
        if filters and not filters.is_empty():
            payload["filters"] = filters.model_dump(exclude_none=True)
        return payload

    async def preview_frequency(
        self,
        cond: Condition | ConditionGroup,
        market: str = "A_SHARE",
        days: int = 30,
        filters: ScreenFilters | None = None,
    ) -> dict[str, Any]:
        """Compute daily hit-frequency previews with optional ``symbol_meta`` filtering."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        allowed_symbols: list[str] | None = None
        if self.symbol_meta is not None and filters is not None and not filters.is_empty():
            allowed_symbols = await self.symbol_meta.filter_symbols(market, filters)
        return await self.ck.preview_frequency(
            cond,
            market=market,
            days=days,
            allowed_symbols=allowed_symbols,
        )

    async def chat(
        self,
        question: str,
        prev_condition: dict[str, Any] | None = None,
        prev_filters: dict[str, Any] | None = None,
        prev_sort_by: str = "pct_desc",
        market: str = "A_SHARE",
        limit: int = 50,
        client_ip: str | None = None,
        prev_summary: AIChatPrevSummary | dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        """Multi-turn conversational screener compiling incremental DSL updates."""
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        base_sort = prev_sort_by if prev_sort_by in EXTENDED_SORT_WHITELIST else "pct_desc"
        safe_prev_summary = sanitize_prev_summary(prev_summary)

        safe_prev_condition: dict[str, Any] | None = None
        if prev_condition is not None:
            parsed_prev = parse_condition(prev_condition)
            if not isinstance(parsed_prev, UnknownResult):
                safe_prev_condition = json.loads(to_json(parsed_prev))
        safe_prev_filters: dict[str, Any] = {}
        if prev_filters is not None:
            parsed_prev_filters = parse_filters(prev_filters)
            if parsed_prev_filters is not None:
                safe_prev_filters = parsed_prev_filters.model_dump(exclude_none=True)

        ctx_state = {
            "prev_condition": safe_prev_condition,
            "prev_filters": safe_prev_filters,
            "prev_sort_by": base_sort,
            "prev_summary": safe_prev_summary,
        }
        user_msg = f"上一轮状态：{json.dumps(ctx_state, ensure_ascii=False)}\n用户当前输入：{q}"
        text, _channel = await self.llm.complete(
            CHAT_SYSTEM_PROMPT,
            user_msg,
            max_tokens=800,
            client_ip=client_ip,
        )
        try:
            obj = _extract_json(text)
        except ValueError as exc:
            raise UnknownCondition(str(exc)) from exc

        if obj.get("type") == "UNKNOWN":
            unk = parse_condition(obj)
            assert isinstance(unk, UnknownResult)
            mode, explain = finalize_unknown(unk.mode, unk.explain, q, safe_prev_summary)
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "condition_version": 2,
            }

        raw_cond = obj.get("condition") if "condition" in obj else obj
        if raw_cond is None and safe_prev_condition is not None:
            raw_cond = safe_prev_condition
        try:
            cond = parse_condition(raw_cond)
        except ValueError as exc:
            raise UnknownCondition(str(exc)) from exc
        if isinstance(cond, UnknownResult):
            mode, explain = finalize_unknown(cond.mode, cond.explain, q, safe_prev_summary)
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "condition_version": 2,
            }

        raw_filters = obj.get("filters") if "filters" in obj else safe_prev_filters
        try:
            filters = parse_filters(raw_filters)
        except ValueError as exc:
            raise UnknownCondition(f"invalid filters: {exc}") from exc

        sort_by = obj.get("sort_by") if obj.get("sort_by") in EXTENDED_SORT_WHITELIST else base_sort
        changes = str(obj.get("changes") or "").strip()[:200]
        screened = await self.screen(cond, market=market, limit=limit, sort_by=sort_by, filters=filters)
        return {
            "condition": screened["condition"],
            "filters": filters.model_dump(exclude_none=True) if filters else {},
            "sort_by": sort_by,
            "market": market,
            "changes": changes,
            "symbols": screened["symbols"],
            "summary": screened["summary"],
            "condition_version": 2,
        }

    async def query(
        self,
        question: str,
        limit: int = 50,
        client_ip: str | None = None,
        market: str = "A_SHARE",
        sort_by: str = "pct_desc",
    ) -> dict[str, Any]:
        """Parse natural language via cache/LLM and execute a live ClickHouse screen."""
        ctx = QueryContext(
            question=question,
            limit=limit,
            client_ip=client_ip,
            market=market,
            sort_by=sort_by,
        )
        await self._pipeline.run(ctx)
        if isinstance(ctx.condition, UnknownResult):
            return {
                "condition": {"type": "UNKNOWN", "mode": ctx.condition.mode},
                "explain": ctx.condition.explain,
                "symbols": [],
                "condition_version": 2,
                "cached": ctx.cached,
            }
        assert ctx.condition is not None
        return {
            "condition": json.loads(to_json(ctx.condition)),
            "symbols": ctx.rows,
            "sort_by": sort_by,
            "market": market,
            "condition_version": 2,
            "cached": ctx.cached,
        }
