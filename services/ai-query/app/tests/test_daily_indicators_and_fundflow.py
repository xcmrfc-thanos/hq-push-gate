"""日频技术指标宽表计算 + 资金流/概念/ROE 选股过滤单元测试（零容器依赖）。"""
from __future__ import annotations

import asyncio
import datetime
import importlib.util
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(ROOT / "ai-query"))

from app.application.summary import build_screen_summary
from app.domain.condition import ScreenFilters, parse_filters
from app.infrastructure.symbol_repo import SymbolMetaRepo


def _load_indicator_module():
    spec = importlib.util.spec_from_file_location(
        "compute_daily_indicators", ROOT / "scripts" / "daily" / "compute_daily_indicators.py"
    )
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def _make_bars(closes: list[float], volumes: list[float] | None = None) -> list[dict]:
    start = datetime.date(2026, 6, 1)
    vols = volumes or [1_000_000.0] * len(closes)
    bars = []
    for i, c in enumerate(closes):
        prev = closes[i - 1] if i > 0 else c
        pct = ((c - prev) / prev * 100.0) if prev > 0 else 0.0
        bars.append({
            "date": (start + datetime.timedelta(days=i)).isoformat(),
            "open": round(c * 0.99, 4),
            "high": round(c * 1.01, 4),
            "low": round(c * 0.98, 4),
            "close": c,
            "pct_chg": round(pct, 4),
            "volume": vols[i],
            "amount": round(c * vols[i], 2),
        })
    return bars


def test_compute_indicators_uptrend_ma_bull_new_high_consec_up():
    mod = _load_indicator_module()
    # 65 天单边稳步上涨：必触发 ma_bull=1、is_new_high_20d=1、is_new_high_60d=1、高 RSI、连涨 64 天
    closes = [10.0 + i * 0.25 for i in range(65)]
    vols = [1_000_000.0] * 64 + [2_500_000.0]
    rows = mod.compute_indicators_for_symbol("A_SHARE", "600519", _make_bars(closes, vols), emit_last_n=2, ingest_version=42)
    assert len(rows) == 2
    last = rows[-1]
    assert last["symbol"] == "600519"
    assert last["ingest_version"] == 42
    assert last["ma5"] > last["ma10"] > last["ma20"] > last["ma60"] > 0
    assert last["ma_bull"] == 1
    assert last["is_new_high_20d"] == 1
    assert last["is_new_high_60d"] == 1
    assert last["consec_up_days"] == 64
    assert last["consec_down_days"] == 0
    assert last["vol_ratio_5d"] == 2.5
    assert 90.0 <= last["rsi14"] <= 100.0


def test_compute_indicators_macd_golden_cross():
    mod = _load_indicator_module()
    # 先 35 天缓跌使 DIF < DEA，随后快速反弹触发 MACD 金叉
    closes = [30.0 - i * 0.25 for i in range(35)] + [21.5, 22.4, 23.8, 25.5, 27.6, 30.0]
    rows = mod.compute_indicators_for_symbol("A_SHARE", "000001", _make_bars(closes), emit_last_n=10)
    assert any(r["macd_cross"] == 1 for r in rows), "expected MACD golden cross during rebound"


def test_screen_filters_fundflow_concepts_roe_and_summary():
    f = parse_filters({
        "exclude_st": True,
        "concepts": [" 人工智能 ", "算力", ""],
        "main_inflow_min": 50_000_000,
        "main_inflow_pct_min": 5.5,
        "roe_min": 15.0,
    })
    assert isinstance(f, ScreenFilters)
    assert not f.is_empty()
    assert f.concepts == ["人工智能", "算力"]
    assert f.main_inflow_min == 50_000_000
    assert f.roe_min == 15.0

    summary = build_screen_summary(
        [{"symbol": "300308", "name": "中际旭创", "industry": "通信设备", "pct": 6.2, "amount": 2.4e9}],
        f,
    )
    joined = " ".join(summary["highlights"])
    assert "概念:人工智能/算力" in joined
    assert "主力净流入>=5000.0万元" in joined
    assert "主力占比>=5.5%" in joined
    assert "ROE>=15%" in joined


def test_symbol_meta_repo_filter_symbols_sql_bindings():
    executed: list[tuple[str, tuple]] = []

    class FakeCursor:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        async def execute(self, sql, args):
            executed.append((sql, args))

        async def fetchall(self):
            return [("300308",), ("688041",)]

    class FakeConn:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        def cursor(self):
            return FakeCursor()

    class FakePool:
        def connection(self):
            return FakeConn()

    repo = SymbolMetaRepo(FakePool())
    f = ScreenFilters(concepts=["算力"], main_inflow_min=3e7, main_inflow_pct_min=4.0, roe_min=12.0)
    syms = asyncio.run(repo.filter_symbols("A_SHARE", f))
    assert syms == ["300308", "688041"]
    assert len(executed) == 1
    sql, args = executed[0]
    assert "concepts ILIKE %s" in sql
    assert "main_net_inflow >= %s" in sql
    assert "main_inflow_pct >= %s" in sql
    assert "roe >= %s" in sql
    assert "%算力%" in args and 3e7 in args and 4.0 in args and 12.0 in args
