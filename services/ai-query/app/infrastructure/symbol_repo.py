"""Read-only PostgreSQL repository for ``symbol_meta`` lookup and fundamental filtering."""
from __future__ import annotations

import logging
import math
from typing import Any

from ..domain.condition import ScreenFilters

log = logging.getLogger("ai-query.symbol")


class FilterBackendUnavailableError(RuntimeError):
    """Raised when explicit filters require ``symbol_meta`` but PostgreSQL is unavailable."""


_FUNDAMENTAL_SORTS: dict[str, tuple[str, bool]] = {
    "pe_asc": ("pe_ttm", False),
    "pe_desc": ("pe_ttm", True),
    "market_cap_desc": ("market_cap", True),
    "market_cap_asc": ("market_cap", False),
    "turnover_desc": ("turnover_rate", True),
    "main_inflow_desc": ("main_net_inflow", True),
    "roe_desc": ("roe", True),
}


def _row_number(value: Any) -> float | None:
    if value is None or isinstance(value, bool):
        return None
    try:
        num = float(value)
    except (TypeError, ValueError):
        return None
    if not math.isfinite(num):
        return None
    return num


def sort_rows_by_fundamental(rows: list[dict[str, Any]], sort_by: str) -> list[dict[str, Any]]:
    """Sort rows by a canonical fundamental metric, placing missing/non-numeric values last."""
    spec = _FUNDAMENTAL_SORTS.get(sort_by)
    if spec is None:
        raise ValueError(f"unsupported fundamental sort: {sort_by}")
    field, reverse = spec

    def key(row: dict[str, Any]) -> tuple[int, float]:
        num = _row_number(row.get(field))
        if num is None:
            return (1, 0.0)
        return (0, -num if reverse else num)

    return sorted(rows, key=key)


def _escape_like(value: str) -> str:
    """Escape LIKE/ILIKE wildcards (backslash first) so input cannot broaden matching."""
    return value.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")


class SymbolMetaRepo:
    """Repository providing metadata enrichment and fail-closed parameterized filtering."""

    sort_rows_by_fundamental = staticmethod(sort_rows_by_fundamental)

    def __init__(self, pool: Any) -> None:
        self._pool = pool

    async def lookup(self, market: str, symbols: list[str]) -> dict[str, dict[str, Any]]:
        """Best-effort lookup of display metadata and fundamental attributes."""
        if self._pool is None or not symbols:
            return {}
        unique = list(dict.fromkeys(s for s in symbols if s))
        if not unique:
            return {}
        placeholders = ",".join(["%s"] * len(unique))
        sql = (
            "SELECT symbol, name, COALESCE(board, ''), COALESCE(market_board, ''), "
            "COALESCE(industry, COALESCE(board, '')), is_st, market_cap, pe_ttm, pb, "
            "turnover_rate, volume_ratio, COALESCE(concepts, ''), main_net_inflow, main_inflow_pct, roe "
            f"FROM symbol_meta WHERE market=%s AND symbol IN ({placeholders})"
        )
        try:
            async with self._pool.connection() as conn, conn.cursor() as cur:
                await cur.execute(sql, (market, *unique))
                rows = await cur.fetchall()
            return {
                str(r[0]): {
                    "name": str(r[1] or ""),
                    "board": str(r[2] or ""),
                    "market_board": str(r[3] or ""),
                    "industry": str(r[4] or ""),
                    "is_st": bool(r[5]),
                    "market_cap": float(r[6]) if r[6] is not None else None,
                    "pe_ttm": float(r[7]) if r[7] is not None else None,
                    "pb": float(r[8]) if r[8] is not None else None,
                    "turnover_rate": float(r[9]) if r[9] is not None else None,
                    "volume_ratio": float(r[10]) if r[10] is not None else None,
                    "concepts": str(r[11] or ""),
                    "main_net_inflow": float(r[12]) if r[12] is not None else None,
                    "main_inflow_pct": float(r[13]) if r[13] is not None else None,
                    "roe": float(r[14]) if r[14] is not None else None,
                }
                for r in rows
            }
        except Exception as exc:  # noqa: BLE001 enrichment is best-effort
            log.warning("symbol_meta lookup failed: %s", exc)
            return {}

    async def filter_symbols(self, market: str, filters: ScreenFilters | None) -> list[str] | None:
        """Filter candidate symbols in PostgreSQL; fails closed when explicit filters cannot run."""
        if filters is None or filters.is_empty():
            return None
        if self._pool is None:
            raise FilterBackendUnavailableError("symbol filter store unavailable")
        clauses = ["market=%s", "status=1"]
        args: list[Any] = [market]
        if filters.exclude_st:
            clauses.append("is_st = FALSE")
        if filters.boards:
            ph = ",".join(["%s"] * len(filters.boards))
            clauses.append(f"market_board IN ({ph})")
            args.extend(filters.boards)
        if filters.industries:
            like_parts = []
            for ind in filters.industries:
                like_parts.append("(industry ILIKE %s ESCAPE '\\' OR board ILIKE %s ESCAPE '\\')")
                pat = f"%{_escape_like(ind)}%"
                args.extend([pat, pat])
            clauses.append("(" + " OR ".join(like_parts) + ")")
        if filters.concepts:
            concept_parts = []
            for concept in filters.concepts:
                concept_parts.append(
                    "(concepts ILIKE %s ESCAPE '\\' OR industry ILIKE %s ESCAPE '\\' "
                    "OR board ILIKE %s ESCAPE '\\')"
                )
                pat = f"%{_escape_like(concept)}%"
                args.extend([pat, pat, pat])
            clauses.append("(" + " OR ".join(concept_parts) + ")")
        if filters.pe_min is not None:
            clauses.append("pe_ttm >= %s")
            args.append(filters.pe_min)
        if filters.pe_max is not None:
            clauses.append("pe_ttm > 0 AND pe_ttm <= %s")
            args.append(filters.pe_max)
        if filters.pb_max is not None:
            clauses.append("pb > 0 AND pb <= %s")
            args.append(filters.pb_max)
        if filters.market_cap_min is not None:
            clauses.append("market_cap >= %s")
            args.append(filters.market_cap_min)
        if filters.market_cap_max is not None:
            clauses.append("market_cap <= %s")
            args.append(filters.market_cap_max)
        if filters.turnover_min is not None:
            clauses.append("turnover_rate >= %s")
            args.append(filters.turnover_min)
        if filters.vol_ratio_min is not None:
            clauses.append("volume_ratio >= %s")
            args.append(filters.vol_ratio_min)
        if filters.main_inflow_min is not None:
            clauses.append("main_net_inflow >= %s")
            args.append(filters.main_inflow_min)
        if filters.main_inflow_pct_min is not None:
            clauses.append("main_inflow_pct >= %s")
            args.append(filters.main_inflow_pct_min)
        if filters.roe_min is not None:
            clauses.append("roe >= %s")
            args.append(filters.roe_min)

        sql = f"SELECT symbol FROM symbol_meta WHERE {' AND '.join(clauses)} LIMIT 6000"
        try:
            async with self._pool.connection() as conn, conn.cursor() as cur:
                await cur.execute(sql, tuple(args))
                rows = await cur.fetchall()
            return [str(r[0]) for r in rows]
        except Exception as exc:  # noqa: BLE001 fail-closed on explicit filter errors
            log.warning("symbol_meta filter_symbols unavailable: %s", exc)
            raise FilterBackendUnavailableError("symbol filter store unavailable") from exc
