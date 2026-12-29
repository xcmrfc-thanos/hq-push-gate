"""ai-query FastAPI entrypoint for natural-language stock screening.

Run: ``python3 -m uvicorn app.main:app --host 127.0.0.1 --port 23041`` (cwd: ``services/ai-query``).
"""
from __future__ import annotations

import asyncio
import logging
import os
from contextlib import asynccontextmanager, suppress
from typing import Any

import httpx
import redis.asyncio as aioredis
from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.middleware.cors import CORSMiddleware
from fastapi.responses import JSONResponse
from psycopg.conninfo import make_conninfo
from psycopg_pool import AsyncConnectionPool

from .api.internal import fewshot_router
from .api.internal import router as internal_router
from .api.routes import router
from .api.scores import internal_ai_router, scores_router
from .application.nl2cond import AIQueryService
from .infrastructure.clickhouse import ClickHouseReader
from .infrastructure.fewshot_repo import FewshotRepo
from .infrastructure.llm_gateway import (
    CircuitBreakerState,
    DailyQuotaLimiter,
    GatewayConfig,
    LLMGateway,
)
from .infrastructure.llm_repo import ChannelRepo
from .infrastructure.logging_setup import configure_logging
from .infrastructure.market_snapshot import MarketSnapshotStore
from .infrastructure.redis_cache import CondCache
from .infrastructure.symbol_repo import SymbolMetaRepo
from .infrastructure.tracing import (
    OTLPHttpExporter,
    current_traceparent,
    format_traceparent,
    new_span_id,
    new_trace_id,
    parse_traceparent,
    reset_client_ip,
    reset_user_id,
    set_client_ip,
    set_otlp_exporter,
    set_user_id,
    start_span,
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
    version="1.0.0",
    docs_url=None if _is_prod else "/docs",
    redoc_url=None if _is_prod else "/redoc",
    openapi_url=None if _is_prod else "/openapi.json",
)

# Optional CORS configuration for lite/local browser development.
_cors_raw = os.environ.get("AI_CORS_ORIGINS", "").strip()
if _cors_raw:
    _cors_origins = [o.strip() for o in _cors_raw.split(",") if o.strip()]
    app.add_middleware(
        CORSMiddleware,
        allow_origins=_cors_origins,
        allow_credentials=True,
        allow_methods=["*"],
        allow_headers=["*"],
        expose_headers=["traceparent"],
    )


@app.exception_handler(RequestValidationError)
async def _validation_error_handler(_request: Request, exc: RequestValidationError) -> JSONResponse:
    """Normalize validation errors into the unified ``{code, msg}`` envelope."""
    errs = exc.errors()
    if errs:
        first = errs[0]
        loc = ".".join(str(x) for x in first.get("loc", []) if x != "body")
        msg = (
            f"{loc}: {first.get('msg', 'invalid parameter')}"
            if loc
            else str(first.get("msg", "invalid parameter"))
        )
    else:
        msg = "invalid request parameters"
    return JSONResponse({"code": 40001, "msg": msg}, status_code=400)


app.include_router(router)
app.include_router(scores_router)
app.include_router(internal_router)
app.include_router(fewshot_router)
app.include_router(internal_ai_router)

_TRUSTED_PROXY_CACHE: tuple[str, TrustedProxyConfig] | None = None


def _trusted_proxy_config() -> TrustedProxyConfig:
    """Cache parsed ``HQ_TRUSTED_PROXIES`` keyed by raw env value."""
    global _TRUSTED_PROXY_CACHE
    raw = os.environ.get("HQ_TRUSTED_PROXIES")
    key = raw if raw is not None else DEFAULT_TRUSTED_PROXIES
    if _TRUSTED_PROXY_CACHE is None or _TRUSTED_PROXY_CACHE[0] != key:
        _TRUSTED_PROXY_CACHE = (key, TrustedProxyConfig.from_env(raw))
    return _TRUSTED_PROXY_CACHE[1]


@app.middleware("http")
async def trace_middleware(request: Request, call_next: Any) -> Any:
    """Propagate pure W3C ``traceparent`` and resolve trusted proxy client IP / identity."""
    incoming = parse_traceparent(request.headers.get("traceparent"))
    tid = incoming[0] if incoming else new_trace_id()
    parent_span = incoming[1] if incoming else None

    trust = _trusted_proxy_config()
    peer = request.client.host if request.client else ""
    client_ip = resolve_client_ip(peer, request.headers.get("x-forwarded-for"), trust)
    ident = resolve_identity(request.headers, peer, trust)
    user_id = ident.uid
    rdb = getattr(request.app.state, "rdb", None)
    if await identity_revoked(rdb, ident.uid, ident.jti):
        return JSONResponse(
            {"code": 40101, "msg": "unauthorized"},
            status_code=401,
            headers={"traceparent": format_traceparent(tid, new_span_id())},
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
        tp = current_traceparent(span_id=span.span_id)
        t_ip, t_user = set_client_ip(client_ip), set_user_id(user_id)
        try:
            response = await call_next(request)
        except Exception:  # noqa: BLE001 attach traceparent even on unhandled 500s
            log.exception("unhandled exception during %s %s", request.method, request.url.path)
            response = JSONResponse({"code": 50000, "msg": "internal server error"}, status_code=500)
        finally:
            reset_user_id(t_user)
            reset_client_ip(t_ip)
        response.headers["traceparent"] = tp
        return response


def _env(name: str, default: str = "") -> str:
    return os.environ.get(name, default).strip()


def _pg_conninfo() -> str | None:
    """Build PostgreSQL conninfo when ``HQ_PG_HOST`` and ``HQ_PG_PASSWORD`` are configured."""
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
    """Fail fast in ``prod`` when required secrets or credentials are missing or weak."""
    if _env("HQ_PROFILE") != "prod":
        return
    missing: list[str] = []
    if not _env("HQ_MASTER_KEYS") and not _env("LLM_API_KEY"):
        missing.append("HQ_MASTER_KEYS or LLM_API_KEY")
    if not _env("INTERNAL_TOKEN"):
        missing.append("INTERNAL_TOKEN")
    if not (_env("HQ_JWT_KEYS") or _env("HQ_JWT_SECRET")):
        missing.append("HQ_JWT_KEYS or HQ_JWT_SECRET")
    ck_password = os.environ.get("HQ_CLICKHOUSE_PASSWORD", "")
    if not ck_password or ck_password == "hqpush":
        missing.append("HQ_CLICKHOUSE_PASSWORD")
    if missing:
        raise RuntimeError(f"prod profile missing credentials: {'; '.join(missing)}")


@asynccontextmanager
async def lifespan(app: FastAPI):
    _prod_gate()

    pool = None
    conninfo = _pg_conninfo()
    if conninfo:
        try:
            pool = AsyncConnectionPool(
                conninfo=conninfo,
                min_size=1,
                max_size=16,
                kwargs={"autocommit": True, "options": "-c statement_timeout=5000"},
                open=False,
            )
            await pool.open(wait=True, timeout=5.0)
        except Exception as exc:  # noqa: BLE001 degrade to env fallback if DB is unreachable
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
        state=CircuitBreakerState(rdb),
        quota=DailyQuotaLimiter(
            rdb,
            daily_global=int(_env("LLM_DAILY_GLOBAL", "2000")),
            daily_per_ip=int(_env("LLM_DAILY_PER_IP", "50")),
            daily_per_user=int(_env("LLM_DAILY_PER_USER", "100")),
        ),
        cfg=GatewayConfig(max_concurrency=int(_env("LLM_MAX_CONCURRENCY", "10"))),
    )
    prewarm_task = asyncio.create_task(gw.prewarm_loop())
    fewshots = FewshotRepo(pool)
    fewshots.start()
    symbol_meta = SymbolMetaRepo(pool)
    ck = ClickHouseReader(rdb=rdb)
    cache = CondCache(rdb=rdb)
    snapshot_store = MarketSnapshotStore(
        pool=pool,
        ck=ck,
        rdb=rdb,
        hot_interval_s=float(_env("AI_SNAPSHOT_HOT_INTERVAL_S", "2.0") or "2.0"),
        warm_interval_s=float(_env("AI_SNAPSHOT_WARM_INTERVAL_S", "300.0") or "300.0"),
    )
    snapshot_store.start()
    app.state.svc = AIQueryService(
        llm=gw,
        ck=ck,
        cache=cache,
        fewshots=fewshots,
        symbol_meta=symbol_meta,
        snapshot_store=snapshot_store,
    )
    app.state.gw = gw
    app.state.pool = pool
    app.state.rdb = rdb
    app.state.repo = repo
    app.state.fewshots = fewshots
    app.state.ck = ck
    app.state.cache = cache
    app.state.snapshot_store = snapshot_store
    otlp_exporter = OTLPHttpExporter.from_env()
    prev_exporter = set_otlp_exporter(otlp_exporter)
    otlp_exporter.start()
    app.state.otlp_exporter = otlp_exporter
    try:
        yield
    finally:
        prewarm_task.cancel()
        with suppress(asyncio.CancelledError):
            await prewarm_task
        await snapshot_store.aclose()
        await fewshots.aclose()
        await ck.aclose()
        await cache.aclose()
        await http.aclose()
        if pool is not None:
            await pool.close()
        if rdb is not None:
            await rdb.aclose()
        set_otlp_exporter(prev_exporter)
        await otlp_exporter.shutdown()


app.router.lifespan_context = lifespan
