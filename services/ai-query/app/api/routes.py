"""FastAPI public and observability routes for ai-query."""
from __future__ import annotations

import asyncio
import logging
from typing import Any

from fastapi import APIRouter, Request, Response
from fastapi.responses import JSONResponse
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from pydantic import BaseModel, Field

from ..application.followup import AIChatPrevSummary
from ..application.nl2cond import EXTENDED_SORT_WHITELIST, AIQueryService, UnknownCondition
from ..domain.condition import (
    MAX_AMOUNT,
    MAX_PCT,
    MAX_PRICE,
    MAX_VOLUME,
    ConditionShapeError,
    ScoreWeights,
    UnknownResult,
    parse_condition,
    parse_filters,
)
from ..infrastructure.ck_compiler import MARKET_WHITELIST
from ..infrastructure.llm import LLMError
from ..infrastructure.symbol_repo import FilterBackendUnavailableError
from ..infrastructure.tracing import current_client_ip
from ..infrastructure.trusted_proxy import TrustedProxyConfig, resolve_client_ip

router = APIRouter()
log = logging.getLogger("ai-query.api")

_READY_CHECK_TIMEOUT_S = 2.0


def _sort_options() -> list[dict[str, str]]:
    return [
        {"value": "pct_desc", "label": "涨幅由高到低"},
        {"value": "pct_asc", "label": "跌幅由深到浅"},
        {"value": "amount_desc", "label": "成交额由高到低"},
        {"value": "volume_desc", "label": "成交量由高到低"},
        {"value": "last_desc", "label": "股价由高到低"},
        {"value": "last_asc", "label": "股价由低到高"},
        {"value": "pe_asc", "label": "市盈率由低到高"},
        {"value": "pe_desc", "label": "市盈率由高到低"},
        {"value": "market_cap_desc", "label": "总市值由高到低"},
        {"value": "market_cap_asc", "label": "总市值由低到高"},
        {"value": "turnover_desc", "label": "换手率由高到低"},
        {"value": "main_inflow_desc", "label": "主力净流入由高到低"},
        {"value": "roe_desc", "label": "ROE由高到低"},
        {"value": "vol_ratio_desc", "label": "量比由高到低"},
        {"value": "rsi_asc", "label": "RSI由低到高"},
        {"value": "amplitude_desc", "label": "振幅由高到低"},
        {"value": "score_total_desc", "label": "综合评分由高到低"},
        {"value": "score_fundamental_desc", "label": "基本面评分由高到低"},
        {"value": "score_capital_desc", "label": "资金面评分由高到低"},
        {"value": "score_news_desc", "label": "消息面评分由高到低"},
        {"value": "score_behavior_desc", "label": "盘面行为评分由高到低"},
    ]


def build_meta() -> dict[str, Any]:
    """Return canonical metadata for all 20 condition types and 21 sort options."""
    return {
        "condition_version": 2,
        "groups": {"max_depth": 2, "max_items": 10, "subscribable": True},
        "sort_options": _sort_options(),
        "filter_options": {
            "boards": [
                {"value": "MAIN", "label": "主板"},
                {"value": "CHINEXT", "label": "创业板"},
                {"value": "STAR", "label": "科创板"},
                {"value": "BSE", "label": "北交所"},
            ],
        },
        "query_types": [
            {
                "type": "PRICE_ABOVE", "label": "价格高于", "rule_type": "PRICE_ABOVE", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "价格(元)", "type": "float", "gt": 0, "le": MAX_PRICE}],
            },
            {
                "type": "PRICE_BELOW", "label": "价格低于", "rule_type": "PRICE_BELOW", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "价格(元)", "type": "float", "gt": 0, "le": MAX_PRICE}],
            },
            {
                "type": "PRICE_RANGE", "label": "价格区间", "rule_type": "PRICE_RANGE", "scope": "realtime",
                "fields": [
                    {"name": "low", "label": "最低价(元)", "type": "float", "gt": 0, "le": MAX_PRICE},
                    {"name": "high", "label": "最高价(元)", "type": "float", "gt": 0, "le": MAX_PRICE},
                ],
            },
            {
                "type": "PCT_CHANGE", "label": "涨跌幅(%)", "rule_type": "PCT_CHANGE", "scope": "realtime",
                "fields": [
                    {"name": "threshold", "label": "涨跌幅(%)", "type": "float", "ne": 0, "ale": MAX_PCT},
                    {"name": "direction", "label": "方向", "type": "enum",
                     "values": ["up", "down", "both"], "required": False},
                    {"name": "limit", "label": "涨跌停预警", "type": "bool", "required": False},
                ],
            },
            {
                "type": "VOLUME_ABOVE", "label": "成交量高于(股)", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "成交量(股)", "type": "float", "gt": 0, "le": MAX_VOLUME}],
            },
            {
                "type": "VOLUME_BELOW", "label": "成交量低于(股)", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "成交量(股)", "type": "float", "gt": 0, "le": MAX_VOLUME}],
            },
            {
                "type": "PCT_RANGE", "label": "涨跌幅区间(%)", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [
                    {"name": "low_pct", "label": "最低涨跌幅(%)", "type": "float", "ge": -MAX_PCT, "le": MAX_PCT},
                    {"name": "high_pct", "label": "最高涨跌幅(%)", "type": "float", "ge": -MAX_PCT, "le": MAX_PCT},
                    {"name": "direction", "label": "方向", "type": "enum",
                     "values": ["up", "down", "both"], "required": False},
                ],
            },
            {
                "type": "AMOUNT_ABOVE", "label": "成交额高于(元)", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "成交额(元)", "type": "float", "gt": 0, "le": MAX_AMOUNT}],
            },
            {
                "type": "MA_BULL", "label": "均线多头排列", "rule_type": "", "scope": "daily",
                "fields": [],
            },
            {
                "type": "MACD_GOLDEN", "label": "MACD 金叉", "rule_type": "", "scope": "daily",
                "fields": [],
            },
            {
                "type": "RSI_BELOW", "label": "RSI 超卖(≤)", "rule_type": "", "scope": "daily",
                "fields": [{"name": "threshold", "label": "RSI14 上限", "type": "float", "gt": 0, "lt": 100}],
            },
            {
                "type": "RSI_ABOVE", "label": "RSI 强势(≥)", "rule_type": "", "scope": "daily",
                "fields": [{"name": "threshold", "label": "RSI14 下限", "type": "float", "gt": 0, "lt": 100}],
            },
            {
                "type": "NEW_HIGH", "label": "创阶段新高", "rule_type": "", "scope": "daily",
                "fields": [{"name": "period", "label": "周期(日)", "type": "enum", "values": ["20", "60"]}],
            },
            {
                "type": "CONSEC_UP", "label": "连续上涨天数", "rule_type": "", "scope": "daily",
                "fields": [{"name": "days", "label": "连涨天数", "type": "float", "ge": 2, "le": 20}],
            },
            {
                "type": "ABOVE_MA", "label": "站上 N 日均线", "rule_type": "", "scope": "daily",
                "fields": [{"name": "period", "label": "均线周期(日)", "type": "enum",
                            "values": ["5", "10", "20", "60"]}],
            },
            {
                "type": "VOL_RATIO_ABOVE", "label": "5日放量(倍)", "rule_type": "", "scope": "daily",
                "fields": [{"name": "threshold", "label": "量比下限", "type": "float", "gt": 0, "le": MAX_PCT}],
            },
            {
                "type": "AMPLITUDE_ABOVE", "label": "振幅高于(%)", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "振幅下限(%)", "type": "float", "gt": 0, "le": MAX_PCT}],
            },
            {
                "type": "CONSEC_DOWN", "label": "连续下跌天数", "rule_type": "", "scope": "daily",
                "fields": [{"name": "days", "label": "连跌天数", "type": "float", "ge": 2, "le": 20}],
            },
            {
                "type": "MACD_DEATH", "label": "MACD 死叉", "rule_type": "", "scope": "daily",
                "fields": [],
            },
            {
                "type": "LIMIT_UP", "label": "涨停", "rule_type": "INDICATOR", "scope": "realtime",
                "fields": [{"name": "threshold", "label": "涨停阈值(%)", "type": "float",
                            "gt": 0, "le": MAX_PCT, "default": 9.8, "required": False}],
            },
        ],
    }


class ParseReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)


class QueryReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)
    limit: int = Field(default=50, ge=1, le=200)
    market: str = Field(default="A_SHARE")
    sort_by: str = Field(default="pct_desc")
    score_weights: ScoreWeights | None = None


class ChatReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)
    prev_condition: dict[str, Any] | None = None
    prev_filters: dict[str, Any] | None = None
    prev_sort_by: str = Field(default="pct_desc")
    prev_summary: AIChatPrevSummary | None = None
    market: str = Field(default="A_SHARE")
    limit: int = Field(default=50, ge=1, le=200)
    score_weights: ScoreWeights | None = None


class ScreenReq(BaseModel):
    condition: dict[str, Any]
    filters: dict[str, Any] | None = None
    limit: int = Field(default=50, ge=1, le=200)
    market: str = Field(default="A_SHARE")
    sort_by: str = Field(default="pct_desc")
    score_weights: ScoreWeights | None = None


class PreviewFrequencyReq(BaseModel):
    condition: dict[str, Any]
    filters: dict[str, Any] | None = None
    market: str = Field(default="A_SHARE")
    days: int = Field(default=30, ge=1, le=120)


def get_service(request: Request) -> AIQueryService:
    return request.app.state.svc  # type: ignore[no-any-return]


def _client_ip(request: Request) -> str | None:
    ctx_ip = current_client_ip()
    if ctx_ip:
        return ctx_ip
    state_ip = getattr(request.state, "client_ip", None)
    if isinstance(state_ip, str) and state_ip:
        return state_ip
    peer = request.client.host if request.client else ""
    return resolve_client_ip(peer, request.headers.get("x-forwarded-for"), TrustedProxyConfig.from_env())


async def _check_dep(coro: Any) -> bool:
    try:
        res = await asyncio.wait_for(coro, timeout=_READY_CHECK_TIMEOUT_S)
        return True if res is None else bool(res)
    except Exception:  # noqa: BLE001 readiness reports failed dependency status
        return False


@router.get("/healthz")
async def healthz() -> dict[str, Any]:
    """Liveness probe."""
    return {"code": 0, "msg": "ok"}


@router.get("/readyz")
async def readyz(request: Request) -> Response:
    """Bounded readiness probe checking ClickHouse, Redis, and PostgreSQL concurrently."""
    probes: list[tuple[str, Any]] = []
    ck = getattr(request.app.state, "ck", None)
    if ck is not None and hasattr(ck, "ping"):
        probes.append(("clickhouse", _check_dep(ck.ping())))
    rdb = getattr(request.app.state, "rdb", None)
    if rdb is not None:
        probes.append(("redis", _check_dep(rdb.ping())))
    pool = getattr(request.app.state, "pool", None)
    if pool is not None:
        async def _pg_ping() -> bool:
            async with pool.connection() as conn, conn.cursor() as cur:
                await cur.execute("SELECT 1")
                return True

        probes.append(("postgres", _check_dep(_pg_ping())))

    results = await asyncio.gather(*(coro for _name, coro in probes)) if probes else []
    checks = {name: ("ok" if ok else "fail") for (name, _), ok in zip(probes, results, strict=False)}

    failed = [name for name, status in checks.items() if status != "ok"]
    if failed:
        return JSONResponse(
            {"code": 50300, "msg": f"not ready: {', '.join(failed)}", "data": {"checks": checks}},
            status_code=503,
        )
    return JSONResponse({"code": 0, "msg": "ok", "data": {"checks": checks}}, status_code=200)


@router.get("/metrics")
async def metrics() -> Response:
    """Prometheus metrics exposition endpoint."""
    return Response(generate_latest(), media_type=CONTENT_TYPE_LATEST)


@router.get("/api/v1/ai/meta")
async def ai_meta() -> dict[str, Any]:
    """Return canonical screener metadata (20 condition types, 21 sort options)."""
    return {"code": 0, "msg": "ok", "data": build_meta()}


@router.post("/api/v1/ai/parse")
async def ai_parse(req: ParseReq, request: Request) -> Response:
    """Parse natural language into a validated condition without querying ClickHouse."""
    try:
        data = await get_service(request).parse_only(req.q, client_ip=_client_ip(request))
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)},
                status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        log.exception("ai_parse llm failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        log.exception("ai_parse unexpected failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


@router.post("/api/v1/ai/query")
async def ai_query(req: QueryReq, request: Request) -> Response:
    """Parse a natural-language query and run a live ClickHouse stock screen."""
    try:
        extra = {"score_weights": req.score_weights} if req.score_weights is not None else {}
        data = await get_service(request).query(
            req.q,
            req.limit,
            client_ip=_client_ip(request),
            market=req.market,
            sort_by=req.sort_by,
            **extra,
        )
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)},
                status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        log.exception("ai_query llm failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        log.exception("ai_query unexpected failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


@router.post("/api/v1/ai/chat")
async def ai_chat(req: ChatReq, request: Request) -> Response:
    """Run a multi-turn conversational stock screening refinement step."""
    try:
        extra = {"score_weights": req.score_weights} if req.score_weights is not None else {}
        data = await get_service(request).chat(
            req.q,
            prev_condition=req.prev_condition,
            prev_filters=req.prev_filters,
            prev_sort_by=req.prev_sort_by,
            market=req.market,
            limit=req.limit,
            client_ip=_client_ip(request),
            prev_summary=req.prev_summary,
            **extra,
        )
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)},
                status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        log.exception("ai_chat llm failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        log.exception("ai_chat unexpected failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


@router.post("/api/v1/ai/screen")
async def ai_screen(req: ScreenReq, request: Request) -> Response:
    """Execute a structured condition directly against ClickHouse without invoking an LLM."""
    if req.market not in MARKET_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported market: {req.market}"}, status_code=400)
    if req.sort_by not in EXTENDED_SORT_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported sort_by: {req.sort_by}"}, status_code=400)
    try:
        cond = parse_condition(req.condition)
    except ConditionShapeError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except ValueError as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    if isinstance(cond, UnknownResult):
        return JSONResponse({"code": 42201, "msg": "unsupported condition: UNKNOWN"}, status_code=422)
    try:
        filters = parse_filters(req.filters)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": f"invalid filters: {exc}"}, status_code=400)
    try:
        extra = {"score_weights": req.score_weights} if req.score_weights is not None else {}
        data = await get_service(request).screen(
            cond,
            market=req.market,
            limit=req.limit,
            sort_by=req.sort_by,
            filters=filters,
            **extra,
        )
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        log.exception("ai_screen unexpected failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


@router.post("/api/v1/ai/preview-frequency")
async def ai_preview_frequency(req: PreviewFrequencyReq, request: Request) -> Response:
    """Return daily historical hit-frequency stats for a structured condition."""
    if req.market not in MARKET_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported market: {req.market}"}, status_code=400)
    try:
        cond = parse_condition(req.condition)
    except ConditionShapeError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except ValueError as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    if isinstance(cond, UnknownResult):
        return JSONResponse({"code": 42201, "msg": "unsupported condition: UNKNOWN"}, status_code=422)
    try:
        filters = parse_filters(req.filters)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": f"invalid filters: {exc}"}, status_code=400)
    try:
        data = await get_service(request).preview_frequency(
            cond,
            market=req.market,
            days=req.days,
            filters=filters,
        )
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        log.exception("ai_preview_frequency unexpected failure")
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}
