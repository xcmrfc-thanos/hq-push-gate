"""Facade service orchestrating NL-to-condition parsing, live screening, and multi-turn chat."""
from __future__ import annotations

import hashlib
import json
from typing import Any

from ..domain.condition import (
    Condition,
    ConditionGroup,
    ScoreWeights,
    ScreenFilters,
    UnknownResult,
    _extract_json,
    chat_cache_key,
    parse_condition,
    parse_filters,
    to_json,
)
from ..infrastructure.ck_compiler import MARKET_WHITELIST
from ..infrastructure.market_snapshot import MarketSnapshotStore
from .fast_parser import fast_parse_chat
from .followup import AIChatPrevSummary, finalize_unknown, sanitize_prev_summary
from .in_memory_screener import SCORE_SORT_OPTIONS, InMemoryScreener
from .prompts import CHAT_SYSTEM_PROMPT, SYSTEM_PROMPT
from .query_pipeline import (
    EXTENDED_SORT_WHITELIST,
    FUNDAMENTAL_SORT_OPTIONS,
    CacheStep,
    EnrichStep,
    FastParseStep,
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
    "SCORE_SORT_OPTIONS",
    "SYSTEM_PROMPT",
    "UnknownCondition",
    "sanitize_prev_summary",
]


def _normalize_question(question: str) -> str:
    return " ".join(question.strip().split()).lower()


def _hash_state(state: dict[str, Any]) -> str:
    canonical = json.dumps(state, sort_keys=True, ensure_ascii=False, separators=(",", ":"))
    return hashlib.sha256(canonical.encode("utf-8")).hexdigest()


class AIQueryService:
    """High-level application facade delegating screening workflows to ``QueryPipeline``."""

    def __init__(
        self,
        llm: Any,
        ck: Any,
        cache: Any,
        fewshots: Any = None,
        symbol_meta: Any = None,
        snapshot_store: MarketSnapshotStore | None = None,
        *,
        enable_fast_parser: bool = True,
    ) -> None:
        self.llm = llm
        self.ck = ck
        self.cache = cache
        self.fewshots = fewshots
        self.symbol_meta = symbol_meta
        self.snapshot_store = snapshot_store
        self._enable_fast_parser = enable_fast_parser
        self._screener = InMemoryScreener(snapshot_store) if snapshot_store is not None else None
        self._pipeline = QueryPipeline(
            [
                GuardRailStep(),
                FastParseStep(enabled=enable_fast_parser),
                CacheStep(cache),
                NL2CondStep(llm, cache, fewshots),
                ScreenStep(ck, symbol_meta, screener=self._screener),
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
        score_weights: ScoreWeights | None = None,
    ) -> dict[str, Any]:
        """Execute a validated condition (in-memory snapshot or ClickHouse fallback)."""
        ctx = QueryContext(
            condition=cond,
            market=market,
            limit=limit,
            sort_by=sort_by,
            filters=filters,
            score_weights=score_weights,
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
        kwargs: dict[str, Any] = {
            "market": market,
            "days": days,
            "allowed_symbols": allowed_symbols,
        }
        if filters is not None and not filters.is_empty():
            try:
                return await self.ck.preview_frequency(cond, filters=filters, **kwargs)
            except TypeError:
                pass
        return await self.ck.preview_frequency(cond, **kwargs)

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
        score_weights: ScoreWeights | None = None,
    ) -> dict[str, Any]:
        """Multi-turn conversational screener with L0 fast parser and CondCache."""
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

        # L0 deterministic fast path (zero LLM calls).
        if self._enable_fast_parser:
            fast = fast_parse_chat(
                q,
                prev_condition=safe_prev_condition,
                prev_filters=safe_prev_filters,
                prev_sort_by=base_sort,
            )
            if fast is not None:
                screened = await self.screen(
                    fast["condition"],
                    market=market,
                    limit=limit,
                    sort_by=fast["sort_by"],
                    filters=fast["filters"],
                    score_weights=score_weights,
                )
                return {
                    "condition": screened["condition"],
                    "filters": fast["filters"].model_dump(exclude_none=True) if fast["filters"] else {},
                    "sort_by": fast["sort_by"],
                    "market": market,
                    "changes": fast["changes"],
                    "symbols": screened["symbols"],
                    "summary": screened["summary"],
                    "cached": False,
                    "condition_version": 2,
                }

        ctx_state = {
            "prev_condition": safe_prev_condition,
            "prev_filters": safe_prev_filters,
            "prev_sort_by": base_sort,
            "prev_summary": safe_prev_summary,
        }
        c_key = chat_cache_key(_hash_state(ctx_state), _normalize_question(q))
        if self.cache is not None:
            hit = await self.cache.get(c_key)
            if isinstance(hit, dict):
                if hit.get("type") == "UNKNOWN":
                    return {
                        "condition": {"type": "UNKNOWN", "mode": hit.get("mode", "unsupported")},
                        "explain": hit.get("explain"),
                        "filters": safe_prev_filters,
                        "sort_by": base_sort,
                        "symbols": [],
                        "cached": True,
                        "condition_version": 2,
                    }
                if isinstance(hit.get("condition"), dict):
                    try:
                        c_cond = parse_condition(hit["condition"])
                        c_filters = parse_filters(hit.get("filters"))
                    except ValueError:
                        c_cond = None
                        c_filters = None
                    if c_cond is not None and not isinstance(c_cond, UnknownResult):
                        c_sort = hit.get("sort_by") if hit.get("sort_by") in EXTENDED_SORT_WHITELIST else base_sort
                        c_changes = str(hit.get("changes") or "").strip()[:200]
                        screened = await self.screen(
                            c_cond,
                            market=market,
                            limit=limit,
                            sort_by=c_sort,
                            filters=c_filters,
                            score_weights=score_weights,
                        )
                        return {
                            "condition": screened["condition"],
                            "filters": c_filters.model_dump(exclude_none=True) if c_filters else {},
                            "sort_by": c_sort,
                            "market": market,
                            "changes": c_changes,
                            "symbols": screened["symbols"],
                            "summary": screened["summary"],
                            "cached": True,
                            "condition_version": 2,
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
            if self.cache is not None:
                await self.cache.put(c_key, {"type": "UNKNOWN", "mode": mode, "explain": explain})
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "cached": False,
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
            if self.cache is not None:
                await self.cache.put(c_key, {"type": "UNKNOWN", "mode": mode, "explain": explain})
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "cached": False,
                "condition_version": 2,
            }

        raw_filters = obj.get("filters") if "filters" in obj else safe_prev_filters
        try:
            filters = parse_filters(raw_filters)
        except ValueError as exc:
            raise UnknownCondition(f"invalid filters: {exc}") from exc

        sort_by = obj.get("sort_by") if obj.get("sort_by") in EXTENDED_SORT_WHITELIST else base_sort
        changes = str(obj.get("changes") or "").strip()[:200]
        cond_dict = json.loads(to_json(cond))
        filters_dict = filters.model_dump(exclude_none=True) if filters else {}
        if self.cache is not None:
            await self.cache.put(
                c_key,
                {
                    "condition": cond_dict,
                    "filters": filters_dict,
                    "sort_by": sort_by,
                    "changes": changes,
                },
            )

        screened = await self.screen(
            cond,
            market=market,
            limit=limit,
            sort_by=sort_by,
            filters=filters,
            score_weights=score_weights,
        )
        return {
            "condition": screened["condition"],
            "filters": filters_dict,
            "sort_by": sort_by,
            "market": market,
            "changes": changes,
            "symbols": screened["symbols"],
            "summary": screened["summary"],
            "cached": False,
            "condition_version": 2,
        }

    async def query(
        self,
        question: str,
        limit: int = 50,
        client_ip: str | None = None,
        market: str = "A_SHARE",
        sort_by: str = "pct_desc",
        score_weights: ScoreWeights | None = None,
    ) -> dict[str, Any]:
        """Parse natural language via L0/cache/LLM and execute a live stock screen."""
        ctx = QueryContext(
            question=question,
            limit=limit,
            client_ip=client_ip,
            market=market,
            sort_by=sort_by,
            score_weights=score_weights,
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
