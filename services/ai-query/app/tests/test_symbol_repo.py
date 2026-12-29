"""Unit tests for SymbolMetaRepo, native BOOLEAN filtering, fundamental sorting, and summaries."""
from __future__ import annotations

import pytest

from app.application.summary import build_screen_summary
from app.domain.condition import ScreenFilters, parse_filters
from app.infrastructure.symbol_repo import (
    FilterBackendUnavailableError,
    SymbolMetaRepo,
    _escape_like,
    sort_rows_by_fundamental,
)
from app.tests.conftest import RecordingPool, run


def test_filter_symbols_uses_native_boolean_and_escapes_like():
    pool = RecordingPool()
    repo = SymbolMetaRepo(pool)
    f = ScreenFilters(
        exclude_st=True,
        industries=["50%_\\x"],
        concepts=["算力"],
        main_inflow_min=3e7,
        main_inflow_pct_min=4.0,
        roe_min=12.0,
    )
    run(repo.filter_symbols("A_SHARE", f))
    sql, args = pool.executed[0]
    assert "is_st = FALSE" in sql
    assert "ESCAPE" in sql
    assert "%50\\%\\_\\\\x%" in args
    assert _escape_like("50%_\\x") == "50\\%\\_\\\\x"


def test_filter_symbols_fails_closed_on_missing_or_broken_pool():
    f = parse_filters({"exclude_st": True})
    with pytest.raises(FilterBackendUnavailableError):
        run(SymbolMetaRepo(None).filter_symbols("A_SHARE", f))

    class BrokenCursor:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            return False

        async def execute(self, sql, args):
            raise RuntimeError("pg down")

    class BrokenConn:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            return False

        def cursor(self):
            return BrokenCursor()

    class BrokenPool:
        def connection(self):
            return BrokenConn()

    broken = SymbolMetaRepo(BrokenPool())
    with pytest.raises(FilterBackendUnavailableError):
        run(broken.filter_symbols("A_SHARE", f))
    assert run(broken.lookup("A_SHARE", ["600519"])) == {}
    assert run(broken.filter_symbols("A_SHARE", None)) is None


def test_sort_rows_by_fundamental_all_sorts_and_immutability():
    rows = [
        {"symbol": "A", "pe_ttm": 30.0, "market_cap": 5e10, "turnover_rate": 2.0, "main_net_inflow": 1e8, "roe": 12.0},
        {"symbol": "B", "pe_ttm": None, "pe": 5.0, "market_cap": None, "turnover_rate": None, "roe": "N/A"},
        {"symbol": "C", "pe_ttm": 10.0, "market_cap": 1e11, "turnover_rate": 8.0, "main_net_inflow": 5e8, "roe": 20.0},
        {"symbol": "D", "pe_ttm": 20.0, "market_cap": 2e10, "turnover_rate": 5.0, "main_net_inflow": -2e7, "roe": 8.0},
    ]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "pe_asc")] == ["C", "D", "A", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "pe_desc")] == ["A", "D", "C", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "market_cap_desc")] == ["C", "A", "D", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "market_cap_asc")] == ["D", "A", "C", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "turnover_desc")] == ["C", "D", "A", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "main_inflow_desc")] == ["C", "A", "D", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "roe_desc")] == ["C", "A", "D", "B"]
    assert [r["symbol"] for r in rows] == ["A", "B", "C", "D"]
    with pytest.raises(ValueError):
        sort_rows_by_fundamental(rows, "evil_desc")


def test_build_screen_summary_empty_and_filtered():
    empty = build_screen_summary([], parse_filters({"exclude_st": True}))
    assert empty["total"] == 0 and empty["top_gainer"] is None
    f = parse_filters({"concepts": ["算力"], "roe_min": 15.0})
    s = build_screen_summary(
        [{"symbol": "300308", "name": "中际旭创", "industry": "通信设备", "pct": 6.2, "amount": 2.4e9}],
        f,
    )
    assert "概念:算力" in " ".join(s["highlights"])
    assert "不构成任何投资建议" in s["disclaimer"]
