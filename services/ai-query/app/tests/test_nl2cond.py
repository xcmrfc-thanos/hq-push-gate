"""Unit tests for AIQueryService, QueryPipeline, prompts, and structured follow-ups."""
from __future__ import annotations

import pytest

from app.application.followup import AIChatPrevSummary, sanitize_prev_summary
from app.application.nl2cond import (
    CHAT_SYSTEM_PROMPT,
    SYSTEM_PROMPT,
    AIQueryService,
    UnknownCondition,
)
from app.domain.condition import parse_condition
from app.infrastructure.ck_compiler import MAX_SCREEN_LIMIT
from app.infrastructure.fewshot import FEW_SHOTS
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, FakeSymbolMeta, run

ALL_REQUIRED_TYPES = {
    "PRICE_ABOVE", "PRICE_BELOW", "PRICE_RANGE", "PCT_CHANGE", "VOLUME_ABOVE",
    "VOLUME_BELOW", "PCT_RANGE", "AMOUNT_ABOVE", "MA_BULL", "MACD_GOLDEN",
    "RSI_BELOW", "RSI_ABOVE", "NEW_HIGH", "CONSEC_UP",
    "ABOVE_MA", "VOL_RATIO_ABOVE", "AMPLITUDE_ABOVE", "CONSEC_DOWN", "MACD_DEATH", "LIMIT_UP",
}
REQUIRED_SORTS = {
    "pct_desc", "pct_asc", "amount_desc", "volume_desc", "last_desc", "last_asc",
    "pe_asc", "pe_desc", "market_cap_desc", "market_cap_asc", "turnover_desc",
    "main_inflow_desc", "roe_desc", "vol_ratio_desc", "rsi_asc", "amplitude_desc",
}


def test_prompts_and_fewshots_cover_all_conditions_and_sorts():
    for blob in (SYSTEM_PROMPT, CHAT_SYSTEM_PROMPT, FEW_SHOTS):
        for ctype in ALL_REQUIRED_TYPES:
            assert ctype in blob, f"missing condition {ctype}"
        for sort_key in REQUIRED_SORTS:
            assert sort_key in blob, f"missing sort {sort_key}"


def test_query_cache_reuses_condition_and_rescreens_live():
    llm = FakeLLM('{"type":"PRICE_ABOVE","threshold":10}')
    ck = FakeCK([{"symbol": "600519", "last": 1330.0, "pct": 2.4, "volume": 1e6}])
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    out1 = run(svc.query("价格超过10元", limit=10))
    out2 = run(svc.query("价格超过10元", limit=20, sort_by="amount_desc", market="HK"))
    assert out1["cached"] is False and out2["cached"] is True
    assert out1["condition_version"] == 2
    assert llm.calls == 1 and ck.calls == 2
    assert ck.last_limit == 20 and ck.last_sort_by == "amount_desc" and ck.last_market == "HK"


def test_query_unknown_and_parse_error():
    svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"MACD是指标"}'), FakeCK(), FakeCache()
    )
    out = run(svc.query("什么是MACD"))
    assert out["condition"] == {"type": "UNKNOWN", "mode": "explain"} and out["symbols"] == []

    bad = AIQueryService(FakeLLM("not valid json"), FakeCK(), FakeCache())
    with pytest.raises(UnknownCondition):
        run(bad.query("天气"))


def test_fundamental_sort_queries_full_candidate_set():
    ck = FakeCK(
        [
            {"symbol": "600519", "last": 1500.0, "pct": 1.2, "volume": 1000, "amount": 1e9},
            {"symbol": "000858", "last": 140.0, "pct": 2.5, "volume": 2000, "amount": 5e8},
        ]
    )
    meta = FakeSymbolMeta(
        {
            "600519": {"name": "贵州茅台", "pe_ttm": 30.0, "roe": 32.0},
            "000858": {"name": "五粮液", "pe_ttm": 15.0, "roe": 22.0},
        }
    )
    svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta)
    out = run(svc.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 1}), limit=1, sort_by="pe_asc"))
    assert ck.last_limit == MAX_SCREEN_LIMIT
    assert ck.last_sort_by == "pct_desc"
    assert [r["symbol"] for r in out["symbols"]] == ["000858"]


def test_sanitize_prev_summary_rejects_raw_strings():
    assert sanitize_prev_summary("命中12只") is None  # type: ignore[arg-type]
    model = AIChatPrevSummary(
        total=12,
        avg_pct=2.345,
        top_industries=[
            {"name": "半导体", "count": 5},
            {"name": "白酒", "count": 3},
            {"name": "医药", "count": 2},
            {"name": "第四", "count": 1},
        ],
        symbols=[{"symbol": "600519", "name": "贵州茅台", "pct": 4.2, "last": 1500.0, "amount": 1.8e9}],
    )
    safe = sanitize_prev_summary(model)
    assert safe is not None
    assert safe["total"] == 12 and safe["avg_pct"] == 2.35
    assert len(safe["top_industries"]) == 3


def test_chat_followup_strips_advice_and_keeps_predictions_unsupported():
    advice_llm = FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"建议买入贵州茅台，目标价2000元"}')
    svc = AIQueryService(advice_llm, FakeCK(), FakeCache())
    summary = AIChatPrevSummary(
        total=2,
        avg_pct=3.5,
        top_industries=[{"name": "白酒", "count": 2}],
        symbols=[
            {"symbol": "600519", "name": "贵州茅台", "pct": 4.2},
            {"symbol": "000858", "name": "五粮液", "pct": 3.5},
        ],
    )
    out = run(svc.chat("对比前两只", prev_summary=summary))
    assert "建议买入" not in out["explain"] and "不构成任何投资建议" in out["explain"]

    pred_llm = FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不预测涨跌"}')
    pred_svc = AIQueryService(pred_llm, FakeCK(), FakeCache())
    pred = run(pred_svc.chat("这批票明天会涨吗", prev_summary=summary))
    assert pred["condition"] == {"type": "UNKNOWN", "mode": "unsupported"}
