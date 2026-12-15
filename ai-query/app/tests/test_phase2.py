"""Phase 2（docs/14 P2-1/P2-2）单测：日频技术指标模型、多轮对话选股、客观摘要、日频指标计算引擎。"""
from __future__ import annotations

import importlib.util
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from fastapi.testclient import TestClient

from app.application.nl2cond import AIQueryService
from app.application.summary import build_screen_summary
from app.domain.condition import (
    ConsecUp, MaBull, MacdGolden, NewHigh, RsiAbove, RsiBelow,
    has_indicator_condition, parse_condition, parse_filters,
)
from app.infrastructure.clickhouse import ClickHouseReader
from app.main import app
from app.tests.test_condition import FakeCK, FakeCache, FakeLLM, FakeSymbolMeta


def test_daily_indicator_models_and_sql_join():
    c = parse_condition({
        "all": [
            {"type": "MA_BULL"},
            {"type": "MACD_GOLDEN"},
            {"type": "NEW_HIGH", "period": "20"},
            {"type": "CONSEC_UP", "days": 3},
            {"type": "RSI_BELOW", "threshold": 30},
            {"type": "RSI_ABOVE", "threshold": 10},
        ]
    })
    assert has_indicator_condition(c) is True
    assert isinstance(parse_condition({"type": "MA_BULL"}), MaBull)
    assert isinstance(parse_condition({"type": "MACD_GOLDEN"}), MacdGolden)
    assert isinstance(parse_condition({"type": "NEW_HIGH", "period": "60"}), NewHigh)
    assert isinstance(parse_condition({"type": "CONSEC_UP", "days": 4}), ConsecUp)
    assert isinstance(parse_condition({"type": "RSI_BELOW", "threshold": 25}), RsiBelow)
    assert isinstance(parse_condition({"type": "RSI_ABOVE", "threshold": 70}), RsiAbove)

    reader = ClickHouseReader(base_url="http://127.0.0.1:23004", lookback_days=7)
    sql, params = reader.build_sql(c, market="A_SHARE", limit=20, allowed_symbols=["600519", "000001"])
    assert "LEFT JOIN (" in sql and "stock_daily_indicator" in sql
    assert "ind_ma_bull = 1" in sql and "ind_macd_cross = 1" in sql
    assert "ind_new_high_20d = 1" in sql and "ind_consec_up >=" in sql
    assert "symbol IN {syms:Array(String)}" in sql
    assert params["syms"] == "['600519','000001']"


def test_chat_multiturn_refinement_and_summary():
    reply = (
        '{"condition":{"all":[{"type":"PCT_CHANGE","threshold":3,"direction":"up"},{"type":"MA_BULL"}]},'
        '"filters":{"exclude_st":true,"boards":["MAIN"],"industries":["白酒"]},'
        '"sort_by":"amount_desc",'
        '"changes":"已叠加均线多头、排除ST、仅看主板白酒并按成交额降序"}'
    )
    ck = FakeCK([
        {"symbol": "600519", "last": 1500.0, "pct": 4.2, "volume": 12000, "amount": 1.8e9,
         "hit_reason": "pct >= 3.0% AND 均线多头排列"},
        {"symbol": "000858", "last": 140.0, "pct": 3.5, "volume": 50000, "amount": 7.0e8,
         "hit_reason": "pct >= 3.0% AND 均线多头排列"},
    ])
    meta_repo = FakeSymbolMeta(
        {
            "600519": {"name": "贵州茅台", "board": "白酒", "industry": "白酒"},
            "000858": {"name": "五粮液", "board": "白酒", "industry": "白酒"},
        },
        filtered=["600519", "000858"],
    )
    app.state.svc = AIQueryService(FakeLLM(reply), ck, FakeCache(), symbol_meta=meta_repo)
    client = TestClient(app)

    resp = client.post("/api/v1/ai/chat", json={
        "q": "去掉ST只要主板白酒，再加均线多头并按成交额排",
        "prev_condition": {"type": "PCT_CHANGE", "threshold": 3, "direction": "up"},
        "prev_filters": {},
        "prev_sort_by": "pct_desc",
    })
    assert resp.status_code == 200
    d = resp.json()["data"]
    assert d["sort_by"] == "amount_desc"
    assert d["filters"]["exclude_st"] is True
    assert d["filters"]["boards"] == ["MAIN"]
    assert ck.last_allowed == ["600519", "000858"]
    assert d["summary"]["total"] == 2
    assert d["summary"]["top_gainer"]["symbol"] == "600519"
    assert d["summary"]["top_industries"][0] == {"name": "白酒", "count": 2}
    assert "不构成任何投资建议" in d["summary"]["disclaimer"]


def test_deterministic_summary_empty():
    s = build_screen_summary([], parse_filters({"exclude_st": True}))
    assert s["total"] == 0 and s["top_gainer"] is None and len(s["highlights"]) == 1


def test_compute_daily_indicators_series():
    mod_path = Path(__file__).resolve().parents[3] / "scripts" / "daily" / "compute_daily_indicators.py"
    spec = importlib.util.spec_from_file_location("compute_daily_indicators", mod_path)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)

    # 构造 25 天稳定上涨序列，应命中均线多头、20日新高与连涨天数 >= 5
    bars = []
    for i in range(25):
        close = 10.0 + i * 0.2
        bars.append({
            "date": f"2026-11-{i + 1:02d}",
            "open": close - 0.1,
            "high": close,
            "low": close - 0.2,
            "close": close,
            "pct_chg": 1.5,
            "volume": 1000.0 if i < 24 else 2500.0,
            "amount": close * (1000.0 if i < 24 else 2500.0),
        })
    ind = mod.compute_indicators_for_series(bars, market="A_SHARE", symbol="600000")
    assert ind is not None
    assert ind["ma_bull"] == 1
    assert ind["is_new_high_20d"] == 1
    assert ind["consec_up_days"] == 25
    assert ind["vol_ratio_5d"] == 2.5
    assert ind["rsi14"] == 100.0
