"""ai-query 进程入口：NL2Condition 自然语言筛选（docs/04 §6 / docs/09 §5.1 Branch 5；B16-A2 lifespan 化）。

启动：py -3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041（工作目录 ai-query/）

装配链（全部可降级，见各模块回退链）：
- PostgreSQL（HQ_PG_* 配齐才建池）：llm_provider/llm_model/fewshot_sample/symbol_meta 数据源；未配或不可达 → LLM_* env 单渠道
- Redis（HQ_REDIS_URL）：熔断态/日配额/条件缓存；不可用 → 进程内兜底
- LLM 预热：启动 + 每 60s GET {base_url}/models 建 TLS 连接入池
"""
from __future__ import annotations

import asyncio
import logging
import os
import uuid
from contextlib import asynccontextmanager

import httpx
import redis.asyncio as aioredis
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from psycopg.conninfo import make_conninfo
from psycopg_pool import AsyncConnectionPool

from .api.internal import router as internal_router
from .api.internal import fewshot_router
from .api.routes import router
from .application.nl2cond import AIQueryService
from .infrastructure.clickhouse import ClickHouseReader
from .infrastructure.fewshot_repo import FewshotRepo
from .infrastructure.llm_gateway import ChannelState, GatewayConfig, LLMGateway, Quota
from .infrastructure.llm_repo import ChannelRepo
from .infrastructure.logging_setup import configure_logging
from .infrastructure.redis_cache import CondCache
from .infrastructure.symbol_repo import SymbolMetaRepo
from .infrastructure.tracing import (
    current_traceparent,
    parse_traceparent,
    reset_client_ip,
    reset_user_id,
    set_client_ip,
    set_user_id,
    start_span,
    trace_id_from_headers,
)
from .infrastructure.trusted_proxy import (
    DEFAULT_TRUSTED_PROXIES,
    TrustedProxyConfig,
    identity_revoked,
    resolve_client_ip,
    resolve_identity,
)

log = logging.getLogger("ai-query")
configure_logging()

_is_prod = os.environ.get("HQ_PROFILE", "").strip() == "prod"
app = FastAPI(
    title="hq-push-gate ai-query",
    version="0.3.0",
    # 生产环境关闭 Swagger / ReDoc / OpenAPI 文档面（docs/13 一「文档站」& docs/14 P1-1）
    docs_url=None if _is_prod else "/docs",
    redoc_url=None if _is_prod else "/redoc",
    openapi_url=None if _is_prod else "/openapi.json",
)


@app.exception_handler(RequestValidationError)
async def _validation_error_handler(_request: Request, exc: RequestValidationError) -> JSONResponse:
    """FastAPI 参数校验错误统一收口为 {code, msg} 信封（docs/11 §2.2 & docs/14 P1-1）。"""
    errs = exc.errors()
    if errs:
        first = errs[0]
        loc = ".".join(str(x) for x in first.get("loc", []) if x != "body")
        msg = f"{loc}: {first.get('msg', 'invalid parameter')}" if loc else str(first.get("msg", "invalid parameter"))
    else:
        msg = "invalid request parameters"
    return JSONResponse({"code": 40001, "msg": msg}, status_code=400)


app.include_router(router)
app.include_router(internal_router)
app.include_router(fewshot_router)


def _trace_id_from_headers(headers) -> str:
    """读取 X-Trace-Id 或 W3C traceparent 的 trace-id（ADR-045）。"""
    return trace_id_from_headers(headers)


_TRUSTED_PROXY_CACHE: tuple[str, TrustedProxyConfig] | None = None


def _trusted_proxy_config() -> TrustedProxyConfig:
    """按 HQ_TRUSTED_PROXIES 环境变量值缓存解析结果（monkeypatch 环境变量即时生效）。"""
    global _TRUSTED_PROXY_CACHE
    raw = os.environ.get("HQ_TRUSTED_PROXIES")
    key = raw if raw is not None else DEFAULT_TRUSTED_PROXIES
    if _TRUSTED_PROXY_CACHE is None or _TRUSTED_PROXY_CACHE[0] != key:
        _TRUSTED_PROXY_CACHE = (key, TrustedProxyConfig.from_env(raw))
    return _TRUSTED_PROXY_CACHE[1]


@app.middleware("http")
async def trace_middleware(request: Request, call_next):
    """trace_id 贯穿 + 可信代理 IP/用户身份解析 + OpenTelemetry 兼容 span/JSON 日志上下文。"""
    tid = _trace_id_from_headers(request.headers) or uuid.uuid4().hex[:16]
    incoming = parse_traceparent(request.headers.get("traceparent"))
    parent_span = incoming[1] if incoming else None

    trust = _trusted_proxy_config()
    peer = request.client.host if request.client else ""
    client_ip = resolve_client_ip(peer, request.headers.get("x-forwarded-for"), trust)
    ident = resolve_identity(request.headers, peer, trust)
    user_id = ident.uid
    rdb = getattr(request.app.state, "rdb", None)
    if await identity_revoked(rdb, ident.uid, ident.jti):
        return JSONResponse(
            {"code": 40101, "msg": "unauthorized"}, status_code=401,
            headers={"X-Trace-Id": tid},
        )

    request.state.trace_id = tid
    request.state.client_ip = client_ip
    request.state.user_id = user_id

    with start_span(
        "http.ai_query",
        kind="server",
        trace_id=tid,
        parent_span_id=parent_span,
        attributes={
            "http.method": request.method,
            "http.route": request.url.path,
            "client.ip": client_ip or "",
            "user.id": user_id or "",
        },
    ) as span:
        t_ip, t_user = set_client_ip(client_ip), set_user_id(user_id)
        try:
            response = await call_next(request)
        finally:
            reset_user_id(t_user)
            reset_client_ip(t_ip)
        response.headers["X-Trace-Id"] = tid
        response.headers["traceparent"] = current_traceparent(span_id=span.span_id)
        return response


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _pg_conninfo() -> str | None:
    """HQ_PG_HOST 配齐才启用 DB 渠道源；密码无默认值（docs/11 §7.2 零字面量）。"""
    host = _env("HQ_PG_HOST")
    if not host:
        return None
    password = os.environ.get("HQ_PG_PASSWORD", "")
    if not password:
        log.warning("HQ_PG_HOST set but HQ_PG_PASSWORD empty; DB channel source disabled")
        return None
    return make_conninfo(
        host=host,
        port=int(_env("HQ_PG_PORT", "23001")),
        user=_env("HQ_PG_USER", "hqpush"),
        password=password,
        dbname=_env("HQ_PG_DB", "hqpush"),
    )


def _prod_gate() -> None:
    """prod 凭据与安全门禁（docs/12 §1.1 #18）：弱/缺凭据 fail-fast 拒绝启动。"""
    if _env("HQ_PROFILE") != "prod":
        return
    missing = []
    if not (_env("HQ_MASTER_KEYS") or _env("HQ_MASTER_KEY")) and not _env("LLM_API_KEY"):
        missing.append("HQ_MASTER_KEYS（DB 渠道解密）或 LLM_API_KEY（env 回退渠道）")
    if not _env("INTERNAL_TOKEN"):
        missing.append("INTERNAL_TOKEN（渠道 admin 鉴权）")
    if not (_env("HQ_JWT_SECRET") or _env("HQ_JWT_KEYS")):
        missing.append("HQ_JWT_SECRET（或 HQ_JWT_KEYS，JWT 验签密钥）")
    ck_password = os.environ.get("HQ_CLICKHOUSE_PASSWORD", "")
    if not ck_password or ck_password == "hqpush":
        missing.append("HQ_CLICKHOUSE_PASSWORD（默认/空密码禁用）")
    if missing:
        raise RuntimeError(f"prod profile missing credentials: {'; '.join(missing)}")


@asynccontextmanager
async def lifespan(app: FastAPI):
    # prod 凭据门禁（docs/12 §1.1 #18）：弱/缺凭据 fail-fast 拒绝启动
    _prod_gate()

    pool = None
    conninfo = _pg_conninfo()
    if conninfo:
        try:
            pool = AsyncConnectionPool(
                conninfo=conninfo,
                min_size=1,
                max_size=5,
                kwargs={"autocommit": True},
                open=False,
            )
            await pool.open(wait=True, timeout=5.0)
        except Exception as exc:  # noqa: BLE001 DB 不可达 → env 回退，服务照常起
            log.warning("postgres pool disabled: %s", exc)
            if pool is not None:
                await pool.close()
            pool = None

    redis_url = _env("HQ_REDIS_URL", "redis://127.0.0.1:23002/0")
    try:
        rdb = aioredis.from_url(redis_url, socket_timeout=2, decode_responses=True)
        await rdb.ping()
    except Exception as exc:  # noqa: BLE001
        log.warning("redis unavailable, in-process fallback state: %s", exc)
        rdb = None

    http = httpx.AsyncClient(
        limits=httpx.Limits(max_keepalive_connections=20, max_connections=100, keepalive_expiry=300.0),
        timeout=httpx.Timeout(30.0, connect=3.0),
    )
    repo = ChannelRepo(pool)
    gw = LLMGateway(
        repo=repo,
        http=http,
        state=ChannelState(rdb),
        quota=Quota(
            rdb,
            daily_global=int(_env("LLM_DAILY_GLOBAL", "2000")),
            daily_per_ip=int(_env("LLM_DAILY_PER_IP", "50")),
            daily_per_user=int(_env("LLM_DAILY_PER_USER", "100")),
        ),
        cfg=GatewayConfig(max_concurrency=int(_env("LLM_MAX_CONCURRENCY", "10"))),
    )
    prewarm_task = asyncio.create_task(gw.prewarm_loop())
    fewshots = FewshotRepo(pool)
    symbol_meta = SymbolMetaRepo(pool)
    ck = ClickHouseReader()
    cache = CondCache(rdb=rdb) if rdb is not None else CondCache()
    app.state.svc = AIQueryService(
        llm=gw, ck=ck, cache=cache, fewshots=fewshots, symbol_meta=symbol_meta,
    )
    app.state.gw = gw
    app.state.pool = pool
    app.state.rdb = rdb
    app.state.repo = repo
    app.state.fewshots = fewshots
    app.state.ck = ck
    app.state.cache = cache
    try:
        yield
    finally:
        prewarm_task.cancel()
        ck.close()
        await cache.aclose()
        await http.aclose()
        if pool is not None:
            await pool.close()
        if rdb is not None:
            await rdb.aclose()


app.router.lifespan_context = lifespan
