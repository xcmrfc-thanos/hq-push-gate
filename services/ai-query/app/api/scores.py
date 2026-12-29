"""4D objective score detail API and internal snapshot cache refresh endpoint."""
from __future__ import annotations

import asyncio
import json
import logging
import re
from typing import Any

from fastapi import APIRouter, Query, Request
from fastapi.responses import JSONResponse

from ..infrastructure.ck_compiler import MARKET_WHITELIST
from .internal import _err, _guard

SCORE_DISCLAIMER = (
    "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。"
)

_SYMBOL_RE = re.compile(r"^[A-Za-z0-9._-]{1,32}$")
log = logging.getLogger("ai-query.scores")

scores_router = APIRouter()
internal_ai_router = APIRouter(prefix="/internal/v1/ai")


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
    except Exception as exc:  # noqa: BLE001 degrade to snapshot fallback
        log.warning("pg latest score query failed for %s/%s: %s", market, symbol, exc)
        return None


async def _fetch_ck_history(ck: Any, market: str, symbol: str, days: int) -> list[dict[str, Any]]:
    if ck is None or not hasattr(ck, "fetch_score_history"):
        return []
    try:
        return await ck.fetch_score_history(market, symbol, days=days)
    except Exception as exc:  # noqa: BLE001 history curve is best-effort
        log.warning("ck score history query failed for %s/%s: %s", market, symbol, exc)
        return []


@scores_router.get("/api/v1/ai/scores/{market}/{symbol}")
async def get_symbol_score(
    market: str,
    symbol: str,
    request: Request,
    days: int = Query(default=30, ge=1, le=120),
) -> Any:
    """Return latest 4D objective scores, factors, and ClickHouse history curve."""
    if market not in MARKET_WHITELIST:
        return JSONResponse({"code": 40001, "msg": f"unsupported market: {market}"}, status_code=400)
    if not _SYMBOL_RE.match(symbol):
        return JSONResponse({"code": 40001, "msg": f"invalid symbol: {symbol}"}, status_code=400)

    pool = getattr(request.app.state, "pool", None)
    ck = getattr(request.app.state, "ck", None)
    store = getattr(request.app.state, "snapshot_store", None)

    latest, history = await asyncio.gather(
        _fetch_pg_latest_score(pool, market, symbol),
        _fetch_ck_history(ck, market, symbol, days),
    )

    if latest is None and store is not None:
        snap_row = store.get_row(market, symbol)
        if snap_row is not None and snap_row.score_total is not None:
            latest = {
                "trade_date": snap_row.score_date or (history[-1]["trade_date"] if history else ""),
                "total_score": round(snap_row.score_total, 2),
                "fundamental_score": round(snap_row.score_fundamental or 0.0, 2),
                "capital_score": round(snap_row.score_capital or 0.0, 2),
                "news_score": round(snap_row.score_news or 0.0, 2),
                "behavior_score": round(snap_row.score_behavior or 0.0, 2),
                "weights": {},
                "factors": {},
                "updated_at": None,
                "name": snap_row.name,
            }

    if latest is None:
        return JSONResponse({"code": 40401, "msg": "score not found"}, status_code=404)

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
        "history": history,
        "disclaimer": SCORE_DISCLAIMER,
    }
    if latest.get("updated_at"):
        data["updated_at"] = latest["updated_at"]
    return {"code": 0, "msg": "ok", "data": data}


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
