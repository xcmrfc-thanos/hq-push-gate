"""Composable pipeline implementing the NL-to-condition screening workflow.

Pipeline order:
    GuardRailStep -> CacheStep -> NL2CondStep -> ScreenStep -> EnrichStep -> SummaryStep
"""
from __future__ import annotations

import json
from dataclasses import dataclass, field
from typing import Any, Protocol

from ..domain.condition import (
    Condition,
    ConditionGroup,
    ScreenFilters,
    UnknownResult,
    cache_key,
    parse_condition,
    to_json,
)
from ..infrastructure.ck_compiler import MARKET_WHITELIST, MAX_SCREEN_LIMIT, SORT_WHITELIST
from ..infrastructure.symbol_repo import sort_rows_by_fundamental
from .prompts import SYSTEM_PROMPT
from .summary import build_screen_summary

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
EXTENDED_SORT_WHITELIST = frozenset(SORT_WHITELIST) | FUNDAMENTAL_SORT_OPTIONS


class UnknownCondition(ValueError):
    """Raised when LLM output cannot be parsed into a whitelisted condition."""


@dataclass
class QueryContext:
    """Mutable state carried across pipeline stages."""

    question: str = ""
    market: str = "A_SHARE"
    limit: int = 50
    sort_by: str = "pct_desc"
    client_ip: str | None = None
    filters: ScreenFilters | None = None
    condition: Condition | ConditionGroup | UnknownResult | None = None
    cached: bool = False
    cache_key: str = ""
    rows: list[dict[str, Any]] = field(default_factory=list)
    summary: dict[str, Any] | None = None
    include_summary: bool = False
    parse_only: bool = False
    skip_parse: bool = False
    halted: bool = False


class PipelineStep(Protocol):
    """Single stage in ``QueryPipeline``."""

    async def execute(self, ctx: QueryContext) -> None: ...


class GuardRailStep:
    """Validate question bounds, market allowlist, and sort allowlist."""

    async def execute(self, ctx: QueryContext) -> None:
        if not ctx.skip_parse:
            q = ctx.question.strip()
            if not q or len(q) > 500:
                raise ValueError("question required (1..500 chars)")
            ctx.question = q
        if not ctx.parse_only:
            if ctx.market not in MARKET_WHITELIST:
                raise ValueError(f"unsupported market: {ctx.market}")
            if ctx.sort_by not in EXTENDED_SORT_WHITELIST:
                raise ValueError(f"unsupported sort_by: {ctx.sort_by}")


class CacheStep:
    """Check the condition cache before calling the LLM."""

    def __init__(self, cache: Any) -> None:
        self._cache = cache

    async def execute(self, ctx: QueryContext) -> None:
        if ctx.skip_parse:
            return
        key = cache_key(ctx.question)
        ctx.cache_key = key
        hit = await self._cache.get(key)
        if hit is None or not isinstance(hit.get("condition"), dict):
            return
        raw = hit["condition"]
        if raw.get("type") == "UNKNOWN":
            mode = raw.get("mode", "unsupported")
            if mode not in ("explain", "off_topic", "unsupported"):
                mode = "unsupported"
            ctx.condition = UnknownResult(mode=mode, explain=hit.get("explain"))
            ctx.cached = True
            ctx.halted = True
            return
        try:
            cond = parse_condition(raw)
        except ValueError:
            return
        if not isinstance(cond, UnknownResult):
            ctx.condition = cond
            ctx.cached = True
            if ctx.parse_only:
                ctx.halted = True


class NL2CondStep:
    """Invoke the LLM with optional few-shot hints, validate output, and populate cache."""

    def __init__(self, llm: Any, cache: Any, fewshots: Any = None) -> None:
        self._llm = llm
        self._cache = cache
        self._fewshots = fewshots

    async def execute(self, ctx: QueryContext) -> None:
        if ctx.skip_parse or ctx.condition is not None:
            return
        extra = ""
        if self._fewshots is not None:
            try:
                shots = await self._fewshots.top_k(ctx.question, k=3)
                if shots:
                    lines = "\n".join(f'"{s["question"]}" -> {s["condition_json"]}' for s in shots)
                    extra = f"\n\n相似问法参考（仅示例，输出仍须符合白名单结构）：\n{lines}"
            except Exception:  # noqa: BLE001 degrade to built-in few-shots
                extra = ""
        text, _channel = await self._llm.complete(
            SYSTEM_PROMPT + extra,
            ctx.question,
            client_ip=ctx.client_ip,
        )
        try:
            cond = parse_condition(text)
        except ValueError as exc:
            if self._fewshots is not None:
                try:
                    await self._fewshots.record_unknown(ctx.question)
                except Exception:  # noqa: BLE001
                    pass
            raise UnknownCondition(str(exc)) from exc

        ctx.condition = cond
        if isinstance(cond, UnknownResult):
            await self._cache.put(
                ctx.cache_key,
                {"condition": {"type": "UNKNOWN", "mode": cond.mode}, "explain": cond.explain},
            )
            ctx.halted = True
            return

        if self._fewshots is not None:
            try:
                await self._fewshots.record_resolved(ctx.question, to_json(cond))
            except Exception:  # noqa: BLE001
                pass
        await self._cache.put(ctx.cache_key, {"condition": json.loads(to_json(cond))})
        if ctx.parse_only:
            ctx.halted = True


class ScreenStep:
    """Filter candidate symbols via ``symbol_meta`` and execute the ClickHouse screen query."""

    def __init__(self, ck: Any, symbol_meta: Any = None) -> None:
        self._ck = ck
        self._symbol_meta = symbol_meta

    async def execute(self, ctx: QueryContext) -> None:
        if ctx.parse_only or ctx.condition is None or isinstance(ctx.condition, UnknownResult):
            return
        allowed_symbols: list[str] | None = None
        if self._symbol_meta is not None and ctx.filters is not None and not ctx.filters.is_empty():
            allowed_symbols = await self._symbol_meta.filter_symbols(ctx.market, ctx.filters)
            if allowed_symbols is not None and len(allowed_symbols) == 0:
                ctx.rows = []
                return

        # Fundamental sorts must cover the full candidate set before slicing to ctx.limit.
        fundamental_sort = ctx.sort_by in FUNDAMENTAL_SORT_OPTIONS
        query_sort = ctx.sort_by if ctx.sort_by in SORT_WHITELIST else "pct_desc"
        query_limit = MAX_SCREEN_LIMIT if fundamental_sort else ctx.limit

        kwargs: dict[str, Any] = {
            "market": ctx.market,
            "limit": query_limit,
            "sort_by": query_sort,
        }
        if allowed_symbols is not None:
            kwargs["allowed_symbols"] = allowed_symbols
        ctx.rows = await self._ck.screen(ctx.condition, **kwargs)


class EnrichStep:
    """Enrich matched rows with ``symbol_meta`` fields and apply fundamental sorting."""

    def __init__(self, symbol_meta: Any = None) -> None:
        self._symbol_meta = symbol_meta

    async def execute(self, ctx: QueryContext) -> None:
        if ctx.parse_only:
            return
        if self._symbol_meta is not None and ctx.rows:
            meta_map = await self._symbol_meta.lookup(
                ctx.market,
                [str(r.get("symbol", "")) for r in ctx.rows],
            )
            enriched: list[dict[str, Any]] = []
            for r in ctx.rows:
                info = meta_map.get(str(r.get("symbol", "")))
                if info:
                    enriched.append(
                        {
                            **r,
                            "name": info.get("name", ""),
                            "board": info.get("board", ""),
                            "market_board": info.get("market_board", ""),
                            "industry": info.get("industry", info.get("board", "")),
                            "concepts": info.get("concepts", ""),
                            "pe_ttm": info.get("pe_ttm"),
                            "pb": info.get("pb"),
                            "market_cap": info.get("market_cap"),
                            "turnover_rate": info.get("turnover_rate"),
                            "volume_ratio": info.get("volume_ratio"),
                            "main_net_inflow": info.get("main_net_inflow"),
                            "main_inflow_pct": info.get("main_inflow_pct"),
                            "roe": info.get("roe"),
                        }
                    )
                else:
                    enriched.append(dict(r))
            ctx.rows = enriched

        if ctx.sort_by in FUNDAMENTAL_SORT_OPTIONS:
            ctx.rows = sort_rows_by_fundamental(ctx.rows, ctx.sort_by)[: ctx.limit]


class SummaryStep:
    """Build a deterministic objective summary when requested."""

    async def execute(self, ctx: QueryContext) -> None:
        if ctx.include_summary and not ctx.parse_only:
            ctx.summary = build_screen_summary(ctx.rows, ctx.filters)


class QueryPipeline:
    """Sequential async pipeline honoring early halt on cache hits or UNKNOWN results."""

    def __init__(self, steps: list[PipelineStep]) -> None:
        self._steps = list(steps)

    async def run(self, ctx: QueryContext) -> QueryContext:
        for step in self._steps:
            if ctx.halted:
                break
            await step.execute(ctx)
        return ctx
