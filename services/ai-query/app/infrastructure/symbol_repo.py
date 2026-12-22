"""标的元数据与基本面/板块过滤适配器（symbol_meta V2/V12，只读、best-effort 可降级）。

用途：
1. lookup()：为选股结果回填股票名称（name）、板块（board/market_board）、行业（industry）、
   市值（market_cap）、PE/PB、换手率、量比；若 V12 新列尚未迁移则自动回退 V2 查询；
2. filter_symbols()：根据 ScreenFilters（exclude_st/boards/industries/pe/pb/market_cap/turnover/vol_ratio）
   执行全参数化 SQL 返回候选标的代码集，用于下推 ClickHouse 裁剪。
"""
from __future__ import annotations

import logging
import math
from typing import Any

from ..domain.condition import ScreenFilters

log = logging.getLogger("ai-query.symbol")


class FilterBackendUnavailableError(RuntimeError):
    """显式 filters 需要 PG symbol_meta，但后端不可用/查询失败（禁止静默降级为未过滤）。"""


_FUNDAMENTAL_SORTS: dict[str, tuple[str, bool]] = {
    "pe_asc": ("pe_ttm", False),
    "pe_desc": ("pe_ttm", True),
    "market_cap_desc": ("market_cap", True),
    "market_cap_asc": ("market_cap", False),
    "turnover_desc": ("turnover_rate", True),
    "main_inflow_desc": ("main_net_inflow", True),
    "roe_desc": ("roe", True),
}

_FIELD_ALIASES: dict[str, tuple[str, ...]] = {
    "pe_ttm": ("pe_ttm", "pe"),
    "turnover_rate": ("turnover_rate", "turnover"),
    "main_net_inflow": ("main_net_inflow", "main_inflow", "main_inflow_min"),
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
    """按基本面字段排序（缺失/非数值自动沉底，稳定排序不修改入参）。"""
    spec = _FUNDAMENTAL_SORTS.get(sort_by)
    if spec is None:
        raise ValueError(f"unsupported fundamental sort: {sort_by}")
    field, reverse = spec

    def key(row: dict[str, Any]):
        keys = _FIELD_ALIASES.get(field, (field,))
        num = None
        for key_name in keys:
            num = _row_number(row.get(key_name))
            if num is not None:
                break
        if num is None:
            return (1, 0.0)
        return (0, -num if reverse else num)

    return sorted(rows, key=key)


def _escape_like(value: str) -> str:
    """转义 LIKE/ILIKE 通配符（反斜杠优先），防止 %/_ 扩大匹配范围。"""
    return value.replace("\\", "\\\\").replace("%", "\\%").replace("_", "\\_")


class SymbolMetaRepo:
    sort_rows_by_fundamental = staticmethod(sort_rows_by_fundamental)

    def __init__(self, pool) -> None:
        self._pool = pool

    async def lookup(self, market: str, symbols: list[str]) -> dict[str, dict[str, Any]]:
        if self._pool is None or not symbols:
            return {}
        unique = list(dict.fromkeys(s for s in symbols if s))
        if not unique:
            return {}
        placeholders = ",".join(["%s"] * len(unique))
        sql_v2 = (
            "SELECT symbol, name, COALESCE(board, ''), COALESCE(market_board, ''), "
            "COALESCE(industry, COALESCE(board, '')), is_st, market_cap, pe_ttm, pb, "
            "turnover_rate, volume_ratio, COALESCE(concepts, ''), main_net_inflow, main_inflow_pct, roe "
            f"FROM symbol_meta WHERE market=%s AND symbol IN ({placeholders})"
        )
        sql_v1 = (
            "SELECT symbol, name, COALESCE(board, ''), COALESCE(market_board, ''), "
            "COALESCE(industry, COALESCE(board, '')), is_st, market_cap, pe_ttm, pb, turnover_rate, volume_ratio "
            f"FROM symbol_meta WHERE market=%s AND symbol IN ({placeholders})"
        )
        try:
            async with self._pool.connection() as conn, conn.cursor() as cur:
                try:
                    await cur.execute(sql_v2, (market, *unique))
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
                except Exception:  # noqa: BLE001 PG V2 尚未迁移时平滑回退 V1 查询
                    await cur.execute(sql_v1, (market, *unique))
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
                        }
                        for r in rows
                    }
        except Exception as exc:  # noqa: BLE001 best-effort
            log.warning("symbol_meta lookup failed: %s", exc)
            return {}

    async def filter_symbols(self, market: str, filters: ScreenFilters | None) -> list[str] | None:
        """按静态/基本面过滤条件查询候选标的列表；无过滤返回 None（不裁剪）。

        显式非空 filters 时若 PG 未配置或查询失败，必须抛出 FilterBackendUnavailableError，
        禁止静默返回全市场未过滤结果。
        """
        if filters is None or filters.is_empty():
            return None
        if self._pool is None:
            raise FilterBackendUnavailableError("symbol filter store unavailable")
        clauses = ["market=%s", "status=1"]
        args: list[Any] = [market]
        if filters.exclude_st:
            clauses.append("is_st=0")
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
                    "OR board ILIKE %s ESCAPE '\\')")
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
        except Exception as exc:  # noqa: BLE001 V12 尚未应用或 DB 故障：fail-closed
            log.warning("symbol_meta filter_symbols unavailable: %s", exc)
            raise FilterBackendUnavailableError("symbol filter store unavailable") from exc
