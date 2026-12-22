"""FastAPI 路由（api 层，docs/04 §6 信封 {code,msg,data}；错误响应带正确 HTTP status，docs/11 §3）。"""
from __future__ import annotations

from fastapi import APIRouter, Request, Response
from fastapi.responses import JSONResponse
from prometheus_client import CONTENT_TYPE_LATEST, generate_latest
from pydantic import BaseModel, Field

from ..application.nl2cond import AIQueryService, EXTENDED_SORT_WHITELIST, UnknownCondition
from ..domain.condition import (
    MAX_AMOUNT, MAX_PCT, MAX_PRICE, MAX_VOLUME, ConditionShapeError, UnknownResult,
    parse_condition, parse_filters,
)
from ..infrastructure.clickhouse import MARKET_WHITELIST, SORT_WHITELIST
from ..infrastructure.llm import LLMError
from ..infrastructure.symbol_repo import FilterBackendUnavailableError
from ..infrastructure.trusted_proxy import TrustedProxyConfig, resolve_client_ip
from ..infrastructure.tracing import current_client_ip

router = APIRouter()


def _base_sort_options() -> list[dict]:
    return [
        {"value": "pct_desc", "label": "涨幅由高到低"},
        {"value": "pct_asc", "label": "跌幅由深到浅"},
        {"value": "amount_desc", "label": "成交额由高到低"},
        {"value": "volume_desc", "label": "成交量由高到低"},
        {"value": "last_desc", "label": "股价由高到低"},
        {"value": "last_asc", "label": "股价由低到高"},
    ]


def _extended_sort_options() -> list[dict]:
    return _base_sort_options() + [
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
    ]


def _extended_query_types() -> list[dict]:
    """Batch 1 新增 6 类日频/实时条件（20 类白名单补齐）。"""
    return [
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
            "type": "AMPLITUDE_ABOVE", "label": "振幅高于(%)", "rule_type": "", "scope": "realtime",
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
            "type": "LIMIT_UP", "label": "涨停", "rule_type": "", "scope": "realtime",
            "fields": [{"name": "threshold", "label": "涨停阈值(%)", "type": "float",
                        "gt": 0, "le": MAX_PCT, "default": 9.8, "required": False}],
        },
    ]


def build_meta(include_extended: bool = False) -> dict:
    """白名单元数据（meta 驱动前端：表单渲染/排序/订阅映射的单一事实源，ADR-042 §8 / docs/14 P1）。

    rule_type = 订阅转换目标（VOLUME_ABOVE/VOLUME_BELOW/PCT_RANGE/AMOUNT_ABOVE/组合条件 → INDICATOR）。
    数值边界与 domain 常量同源。默认保持历史 14 类基础元数据兼容；/api/v1/ai/meta 路由
    使用 include_extended=True 下发全量 20 类条件与 16 种排序（含基本面/指标排序）。
    """
    meta = {
        "condition_version": 2,
        "groups": {"max_depth": 2, "max_items": 10, "subscribable": True},
        "sort_options": _extended_sort_options(),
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
                "fields": [{"name": "threshold", "label": "RSI14 上限", "type": "float", "gt": 0, "le": 99}],
            },
            {
                "type": "RSI_ABOVE", "label": "RSI 强势(≥)", "rule_type": "", "scope": "daily",
                "fields": [{"name": "threshold", "label": "RSI14 下限", "type": "float", "gt": 0, "le": 99}],
            },
            {
                "type": "NEW_HIGH", "label": "创阶段新高", "rule_type": "", "scope": "daily",
                "fields": [{"name": "period", "label": "周期(日)", "type": "enum", "values": ["20", "60"]}],
            },
            {
                "type": "CONSEC_UP", "label": "连续上涨天数", "rule_type": "", "scope": "daily",
                "fields": [{"name": "days", "label": "连涨天数", "type": "float", "ge": 2, "le": 20}],
            },
        ],
    }
    if include_extended:
        meta["query_types"] = meta["query_types"] + _extended_query_types()
    return meta


class ParseReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)


class QueryReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)
    limit: int = Field(default=50, ge=1, le=200)
    market: str = Field(default="A_SHARE")
    sort_by: str = Field(default="pct_desc")


def get_service(request: Request) -> AIQueryService:
    return request.app.state.svc  # type: ignore[no-any-return]


def _client_ip(request: Request) -> str | None:
    """可信代理口径客户端 IP（docs/13 §二）：仅信任 HQ_TRUSTED_PROXIES 的 XFF，右侧剥离代理链。"""
    ctx_ip = current_client_ip()
    if ctx_ip:
        return ctx_ip
    state_ip = getattr(request.state, "client_ip", None)
    if isinstance(state_ip, str) and state_ip:
        return state_ip
    peer = request.client.host if request.client else ""
    return resolve_client_ip(peer, request.headers.get("x-forwarded-for"), TrustedProxyConfig.from_env())


@router.get("/healthz")
async def healthz() -> dict:
    return {"code": 0, "msg": "ok"}


@router.get("/metrics")
async def metrics() -> Response:
    return Response(generate_latest(), media_type=CONTENT_TYPE_LATEST)


@router.get("/api/v1/ai/meta")
async def ai_meta() -> dict:
    """白名单元数据（静态只读，无 LLM 调用；前端表单渲染/订阅映射契约，docs/04 §6）。"""
    return {"code": 0, "msg": "ok", "data": build_meta(include_extended=True)}


@router.post("/api/v1/ai/parse")
async def ai_parse(req: ParseReq, request: Request) -> Response:
    """仅自然语言 → 条件解析（跳过 CK 查询，供前端编排器填充后单次直查，docs/14 P1-1）。"""
    try:
        data = await get_service(request).parse_only(req.q, client_ip=_client_ip(request))
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)}, status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


@router.post("/api/v1/ai/query")
async def ai_query(req: QueryReq, request: Request) -> Response:
    try:
        data = await get_service(request).query(
            req.q, req.limit, client_ip=_client_ip(request), market=req.market, sort_by=req.sort_by,
        )
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)}, status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001 LLM/CK 上游故障降级为 5xxxx
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    # UNKNOWN 结果（explain/off_topic/unsupported）：HTTP 200 code=0，前端展示 explain
    return {"code": 0, "msg": "ok", "data": data}


class ChatReq(BaseModel):
    q: str = Field(min_length=1, max_length=500)
    prev_condition: dict | None = None
    prev_filters: dict | None = None
    prev_sort_by: str = Field(default="pct_desc")
    prev_summary: dict | str | None = None
    market: str = Field(default="A_SHARE")
    limit: int = Field(default=50, ge=1, le=200)


@router.post("/api/v1/ai/chat")
async def ai_chat(req: ChatReq, request: Request) -> Response:
    """多轮对话式选股（docs/14 P2-2）：基于上一轮条件/过滤/排序增量编译并输出客观盘面总结。"""
    try:
        data = await get_service(request).chat(
            req.q,
            prev_condition=req.prev_condition,
            prev_filters=req.prev_filters,
            prev_sort_by=req.prev_sort_by,
            market=req.market,
            limit=req.limit,
            client_ip=_client_ip(request),
            prev_summary=req.prev_summary,
        )
    except UnknownCondition as exc:
        return JSONResponse({"code": 42201, "msg": f"unsupported condition: {exc}"}, status_code=422)
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except LLMError as exc:
        if exc.status == 429:
            return JSONResponse(
                {"code": 42901, "msg": str(exc)}, status_code=429,
                headers={"Retry-After": str(exc.retry_after or 60)},
            )
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


class ScreenReq(BaseModel):
    condition: dict
    filters: dict | None = None
    limit: int = Field(default=50, ge=1, le=200)
    market: str = Field(default="A_SHARE")
    sort_by: str = Field(default="pct_desc")


@router.post("/api/v1/ai/screen")
async def ai_screen(req: ScreenReq, request: Request) -> Response:
    """条件直查（B29 + docs/14 P2 编排器与策略雷达执行口）：跳过 LLM 直接筛 CK + 静态过滤 + 盘面总结。"""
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
        data = await get_service(request).screen(
            cond, market=req.market, limit=req.limit, sort_by=req.sort_by, filters=filters,
        )
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001 CK 上游故障降级为 5xxxx
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}


class PreviewFrequencyReq(BaseModel):
    condition: dict
    filters: dict | None = None
    market: str = Field(default="A_SHARE")
    days: int = Field(default=30, ge=1, le=120)


@router.post("/api/v1/ai/preview-frequency")
async def ai_preview_frequency(req: PreviewFrequencyReq, request: Request) -> Response:
    """近 N 个交易日命中频次预览（冻结契约：{days, avg_daily, max_daily, min_daily, recent, note?}）。"""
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
            cond, market=req.market, days=req.days, filters=filters,
        )
    except ValueError as exc:
        return JSONResponse({"code": 40001, "msg": str(exc)}, status_code=400)
    except FilterBackendUnavailableError:
        return JSONResponse({"code": 50311, "msg": "symbol filter store unavailable"}, status_code=503)
    except Exception:  # noqa: BLE001 CK 上游故障降级为 5xxxx
        return JSONResponse({"code": 50310, "msg": "ai query unavailable"}, status_code=503)
    return {"code": 0, "msg": "ok", "data": data}
