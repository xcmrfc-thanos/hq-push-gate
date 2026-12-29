"""4D objective score API (single + batch) and internal snapshot cache refresh endpoint."""
from __future__ import annotations

import asyncio
import json
import logging
import re
from typing import Any

from fastapi import APIRouter, Query, Request
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field

from ..infrastructure.ck_compiler import MARKET_WHITELIST
from ..infrastructure.market_snapshot import StockRow
from .internal import _err, _guard

SCORE_DISCLAIMER = (
    "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。"
)
MAX_BATCH_SYMBOLS = 200

_SYMBOL_RE = re.compile(r"^[A-Za-z0-9._-]{1,32}$")
log = logging.getLogger("ai-query.scores")

scores_router = APIRouter()
internal_ai_router = APIRouter(prefix="/internal/v1/ai")


class BatchScoreRequest(BaseModel):
    market: str = Field(..., min_length=1)
    symbols: list[str] = Field(..., min_length=1, max_length=MAX_BATCH_SYMBOLS)


def _parse_json_col(raw: Any) -> dict[str, Any]:
    if isinstance(raw, dict):
        return raw
    if isinstance(raw, str) and raw.strip():
        try:
            parsed = json.loads(raw)
            if isinstance(parsed, dict):
                return parsed
        except json.JSONDecodeError:
            return {}
    return {}


def _score_from_snapshot(row: StockRow, *, fallback_date: str = "") -> dict[str, Any]:
    return {
        "trade_date": row.score_date or fallback_date,
        "total_score": round(row.score_total or 0.0, 2),
        "fundamental_score": round(row.score_fundamental or 0.0, 2),
        "capital_score": round(row.score_capital or 0.0, 2),
        "news_score": round(row.score_news or 0.0, 2),
        "behavior_score": round(row.score_behavior or 0.0, 2),
        "weights": {},
        "factors": {},
        "updated_at": None,
        "name": row.name,
    }


def _build_score_payload(
    market: str,
    symbol: str,
    latest: dict[str, Any],
    *,
    history: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    data: dict[str, Any] = {
        "market": market,
        "symbol": symbol,
        "name": latest["name"],
        "trade_date": latest["trade_date"],
        "total_score": latest["total_score"],
        "fundamental_score": latest["fundamental_score"],
        "capital_score": latest["capital_score"],
        "news_score": latest["news_score"],
        "behavior_score": latest["behavior_score"],
        "weights": latest["weights"],
        "factors": latest["factors"],
        "disclaimer": SCORE_DISCLAIMER,
    }
    if history is not None:
        data["history"] = history
    if latest.get("updated_at"):
        data["updated_at"] = latest["updated_at"]
    return data


async def _fetch_pg_latest_score(pool: Any, market: str, symbol: str) -> dict[str, Any] | None:
    if pool is None:
        return None
    sql = (
        "SELECT sc.score_date::text, sc.total_score, sc.fundamental_score, "
        "sc.capital_score, sc.news_score, sc.behavior_score, "
        "sc.weights_json, sc.factors_json, sc.updated_at::text, COALESCE(m.name, '') "
        "FROM symbol_score_latest sc "
        "LEFT JOIN symbol_meta m ON m.market = sc.market AND m.symbol = sc.symbol "
        "WHERE sc.market = %s AND sc.symbol = %s"
    )
    try:
        async with pool.connection() as conn, conn.cursor() as cur:
            await cur.execute(sql, (market, symbol))
            row = await cur.fetchone()
        if not row:
            return None
        return {
            "trade_date": str(row[0] or ""),
            "total_score": round(float(row[1]), 2),
            "fundamental_score": round(float(row[2]), 2),
            "capital_score": round(float(row[3]), 2),
            "news_score": round(float(row[4]), 2),
            "behavior_score": round(float(row[5]), 2),
            "weights": _parse_json_col(row[6]),
            "factors": _parse_json_col(row[7]),
            "updated_at": str(row[8]) if row[8] is not None else None,
            "name": str(row[9] or ""),
        }
    except Exception as exc:  # noqa: BLE001 degrade cleanly on transient DB error
        log.warning("pg latest score query failed for %s/%s: %s", market, symbol, exc)
        return None


async def _fetch_pg_batch_scores(
    pool: Any,
    market: str,
    symbols: list[str],
) -> dict[str, dict[str, Any]]:
    if pool is None or not symbols:
        return {}
    sql = (
        "SELECT sc.symbol, sc.score_date::text, sc.total_score, sc.fundamental_score, "
        "sc.capital_score, sc.news_score, sc.behavior_score, "
        "sc.weights_json, sc.factors_json, sc.updated_at::text, COALESCE(m.name, '') "
        "FROM symbol_score_latest sc "
        "LEFT JOIN symbol_meta m ON m.market = sc.market AND m.symbol = sc.symbol "
        "WHERE sc.market = %s AND sc.symbol = ANY(%s)"
    )
    try:
        async with pool.connection() as conn, conn.cursor() as cur:
            await cur.execute(sql, (market, symbols))
            rows = await cur.fetchall()
        out: dict[str, dict[str, Any]] = {}
        for row in rows:
            sym = str(row[0] or "")
            if not sym:
                continue
            out[sym] = {
                "trade_date": str(row[1] or ""),
                "total_score": round(float(row[2]), 2),
                "fundamental_score": round(float(row[3]), 2),
                "capital_score": round(float(row[4]), 2),
                "news_score": round(float(row[5]), 2),
                "behavior_score": round(float(row[6]), 2),
                "weights": _parse_json_col(row[7]),
                "factors": _parse_json_col(row[8]),
                "updated_at": str(row[9]) if row[9] is not None else None,
                "name": str(row[10] or ""),
            }
        return out
    except Exception as exc:  # noqa: BLE001 degrade cleanly on transient DB error
        log.warning("pg batch score query failed for %s (%d symbols): %s", market, len(symbols), exc)
        return {}


async def _fetch_ck_history(ck: Any, market: str, symbol: str, days: int) -> list[dict[str, Any]]:
    if ck is None or not hasattr(ck, "fetch_score_history"):
        return []
    try:
        return await ck.fetch_score_history(market, symbol, days=days)
    except Exception as exc:  # noqa: BLE001 history curve is best-effort
        log.warning("ck score history query failed for %s/%s: %s", market, symbol, exc)
        return []


@scores_router.get("/api/v1/scores/{market}/{symbol}")
async def get_symbol_score(
    market: str,
    symbol: str,
    request: Request,
    days: int = Query(default=30, ge=1, le=120),
) -> Any:
    """Return latest 4D objective scores (snapshot-first, PG fallback) and ClickHouse history curve."""
    if market not in MARKET_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported market: {market}"}, status_code=400)
    if not _SYMBOL_RE.match(symbol):
        return JSONResponse({"code": 40001, "msg": f"invalid symbol: {symbol}"}, status_code=400)

    pool = getattr(request.app.state, "pool", None)
    ck = getattr(request.app.state, "ck", None)
    store = getattr(request.app.state, "snapshot_store", None)

    snap_row = store.get_row(market, symbol) if store is not None else None
    if snap_row is not None and snap_row.score_total is not None:
        history = await _fetch_ck_history(ck, market, symbol, days)
        latest: dict[str, Any] | None = _score_from_snapshot(
            snap_row,
            fallback_date=history[-1]["trade_date"] if history else "",
        )
    else:
        latest, history = await asyncio.gather(
            _fetch_pg_latest_score(pool, market, symbol),
            _fetch_ck_history(ck, market, symbol, days),
        )

    if latest is None:
        return JSONResponse({"code": 40401, "msg": "score not found"}, status_code=404)

    return {
        "code": 0,
        "msg": "ok",
        "data": _build_score_payload(market, symbol, latest, history=history),
    }


@scores_router.post("/api/v1/scores/batch")
async def batch_symbol_scores(body: BatchScoreRequest, request: Request) -> Any:
    """Return latest 4D objective scores for up to 200 symbols (snapshot-first, single PG ANY fallback)."""
    market = body.market.strip().upper()
    if market not in MARKET_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported market: {market}"}, status_code=400)

    ordered: list[str] = []
    seen: set[str] = set()
    for raw in body.symbols:
        sym = raw.strip()
        if not _SYMBOL_RE.match(sym):
            return JSONResponse({"code": 40001, "msg": f"invalid symbol: {raw}"}, status_code=400)
        if sym not in seen:
            seen.add(sym)
            ordered.append(sym)

    store = getattr(request.app.state, "snapshot_store", None)
    pool = getattr(request.app.state, "pool", None)

    resolved: dict[str, dict[str, Any]] = {}
    missing: list[str] = []
    for sym in ordered:
        snap_row = store.get_row(market, sym) if store is not None else None
        if snap_row is not None and snap_row.score_total is not None:
            resolved[sym] = _score_from_snapshot(snap_row)
        else:
            missing.append(sym)

    if missing:
        pg_rows = await _fetch_pg_batch_scores(pool, market, missing)
        resolved.update(pg_rows)

    items = [
        _build_score_payload(market, sym, resolved[sym])
        for sym in ordered
        if sym in resolved
    ]
    return {"code": 0, "msg": "ok", "data": items}


@internal_ai_router.post("/cache/refresh")
async def refresh_snapshot_cache(request: Request) -> Any:
    """Trigger immediate warm + hot refresh of ``MarketSnapshotStore`` (internal token auth)."""
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    store = getattr(request.app.state, "snapshot_store", None)
    if store is None:
        return _err(50310, "snapshot store unavailable", 503)
    markets = await store.refresh_warm()
    hot_updated = await store.refresh_hot()
    return {
        "code": 0,
        "msg": "ok",
        "data": {
            "markets": markets,
            "hot_updated": hot_updated,
            **store.stats(),
        },
    }
