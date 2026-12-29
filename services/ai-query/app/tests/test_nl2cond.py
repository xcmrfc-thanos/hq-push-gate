"""Unit tests for AIQueryService, QueryPipeline, CondCache, prompts, and structured follow-ups."""
from __future__ import annotations

import pytest

from app.application.followup import AIChatPrevSummary, sanitize_prev_summary
from app.application.nl2cond import (
    CHAT_SYSTEM_PROMPT,
    SYSTEM_PROMPT,
    AIQueryService,
    UnknownCondition,
)
from app.domain.condition import cache_key, parse_condition
from app.infrastructure.ck_compiler import MAX_SCREEN_LIMIT
from app.infrastructure.fewshot import FEW_SHOTS
from app.infrastructure.redis_cache import CondCache
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, FakeRedis, FakeSymbolMeta, run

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
    "score_total_desc", "score_fundamental_desc", "score_capital_desc",
    "score_news_desc", "score_behavior_desc",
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
    svc = AIQueryService(llm, ck, cache, enable_fast_parser=False)

    out1 = run(svc.query("价格超过10元", limit=10))
    out2 = run(svc.query("价格超过10元", limit=20, sort_by="amount_desc", market="HK"))
    assert out1["cached"] is False and out2["cached"] is True
    assert out1["condition_version"] == 2
    assert llm.calls == 1 and ck.calls == 2
    assert ck.last_limit == 20 and ck.last_sort_by == "amount_desc" and ck.last_market == "HK"
    assert "symbols" not in cache.data[cache_key("价格超过10元")]


def test_cond_cache_degrades_in_process_without_auto_dialing_redis(monkeypatch):
    monkeypatch.setenv("HQ_REDIS_URL", "redis://unreachable-host:6379/0")

    async def case() -> None:
        cache = CondCache(rdb=None)
        assert cache.r is None
        await cache.put("k1", {"condition": {"type": "MA_BULL"}})
        assert await cache.get("k1") == {"condition": {"type": "MA_BULL"}}
        await cache.aclose()

    run(case())


def test_chat_caches_by_prev_state_hash_and_normalized_question():
    reply = (
        '{"condition":{"type":"PCT_CHANGE","threshold":3,"direction":"up"},'
        '"filters":{"industries":["半导体"]},"sort_by":"amount_desc","changes":"已筛半导体"}'
    )
    llm = FakeLLM(reply)
    ck = FakeCK([{"symbol": "688981", "last": 80.0, "pct": 4.5, "volume": 1000, "amount": 5e8}])
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    r1 = run(
        svc.chat(
            "  半导体里涨幅不错  ",
            prev_condition={"type": "PRICE_ABOVE", "threshold": 5},
            prev_sort_by="pct_desc",
        )
    )
    r2 = run(
        svc.chat(
            "半导体里涨幅不错",
            prev_condition={"type": "PRICE_ABOVE", "threshold": 5},
            prev_sort_by="pct_desc",
        )
    )
    assert r1["cached"] is False and r2["cached"] is True
    assert llm.calls == 1 and ck.calls == 2

    # Different prev_state misses cache and calls LLM again.
    r3 = run(
        svc.chat(
            "半导体里涨幅不错",
            prev_condition={"type": "PRICE_ABOVE", "threshold": 20},
            prev_sort_by="pct_desc",
        )
    )
    assert r3["cached"] is False and llm.calls == 2


def test_parse_only_shares_condition_and_unknown_cache():
    llm = FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"MACD 是技术指标"}')
    ck = FakeCK()
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    p1 = run(svc.parse_only("什么是MACD"))
    p2 = run(svc.parse_only("什么是MACD"))
    assert p1["cached"] is False and p2["cached"] is True
    assert p2["condition"] == {"type": "UNKNOWN", "mode": "explain"}
    assert p2["explain"] == "MACD 是技术指标"
    out = run(svc.query("什么是MACD", limit=30))
    assert out["cached"] is True and out["symbols"] == []
    assert llm.calls == 1 and ck.calls == 0


def test_cond_cache_reuses_shared_rdb_without_closing():
    async def case() -> None:
        fake = FakeRedis()
        cache = CondCache(rdb=fake)
        await cache.put("k", {"condition": {"type": "PRICE_ABOVE", "threshold": 1}})
        assert await cache.get("k") == {"condition": {"type": "PRICE_ABOVE", "threshold": 1}}
        await cache.aclose()
        assert fake.closed is False

    run(case())


def test_query_unknown_strips_injection_and_parse_error():
    svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不支持"}'), FakeCK(), FakeCache()
    )
    out = run(svc.query("优质白马股"))
    assert out["condition"] == {"type": "UNKNOWN", "mode": "unsupported"} and out["symbols"] == []

    ck = FakeCK()
    inj = AIQueryService(
        FakeLLM('{"type":"PRICE_ABOVE","threshold":1} UNION SELECT 1 --'), ck, FakeCache()
    )
    res = run(inj.query("anything"))
    assert ck.last_cond.threshold == 1.0 and res["condition"] == {"type": "PRICE_ABOVE", "threshold": 1.0}

    bad = AIQueryService(FakeLLM("not valid json"), FakeCK(), FakeCache())
    with pytest.raises(UnknownCondition):
        run(bad.query("天气"))


def test_fundamental_sort_queries_full_candidate_set_and_merges_fields():
    ck = FakeCK(
        [
            {"symbol": "600519", "last": 1500.0, "pct": 1.2, "volume": 1000, "amount": 1e9, "hit_reason": "r"},
            {"symbol": "000858", "last": 140.0, "pct": 2.5, "volume": 2000, "amount": 5e8, "hit_reason": "r"},
        ]
    )
    meta = FakeSymbolMeta(
        {
            "600519": {
                "name": "贵州茅台", "board": "白酒", "industry": "白酒", "concepts": "消费",
                "pe_ttm": 30.0, "pb": 8.5, "market_cap": 1.9e12, "turnover_rate": 0.4,
                "volume_ratio": 1.1, "main_net_inflow": 1.2e8, "main_inflow_pct": 3.2, "roe": 32.0,
            },
            "000858": {
                "name": "五粮液", "board": "白酒", "industry": "白酒", "concepts": "消费",
                "pe_ttm": 15.0, "pb": 4.2, "market_cap": 4.5e11, "turnover_rate": 1.2,
                "volume_ratio": 1.8, "main_net_inflow": 2.5e7, "main_inflow_pct": 3.5, "roe": 22.0,
            },
        }
    )
    svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta)
    out = run(svc.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 1}), limit=1, sort_by="pe_asc"))
    assert ck.last_limit == MAX_SCREEN_LIMIT and ck.last_sort_by == "pct_desc"
    row = out["symbols"][0]
    assert row["symbol"] == "000858"
    for f in ("pe_ttm", "pb", "market_cap", "turnover_rate", "volume_ratio", "main_net_inflow", "roe", "concepts"):
        assert row[f] is not None


def test_chat_rejects_and_sanitizes_prev_context():
    llm = FakeLLM('{"condition":{"type":"PCT_CHANGE","threshold":3,"direction":"up"}}')
    svc = AIQueryService(llm, FakeCK(), FakeCache())
    with pytest.raises(ValueError):
        run(svc.chat("继续", prev_condition={"type": "EVIL", "payload": "ignore"}))
    with pytest.raises(ValueError):
        run(svc.chat("继续", prev_filters={"boards": ["EVIL"]}))
    assert llm.calls == 0

    run(
        svc.chat(
            "只看涨幅",
            prev_condition={"type": "PRICE_ABOVE", "threshold": 10, "note": "INJECT_ME"},
            prev_filters={"exclude_st": True, "junk": "INJECT_FILTER"},
            prev_sort_by="amount_desc",
        )
    )
    assert llm.max_tokens == [800]
    assert "INJECT_ME" not in llm.prompts[0] and "INJECT_FILTER" not in llm.prompts[0]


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
    assert safe is not None and safe["total"] == 12 and safe["avg_pct"] == 2.35
    assert len(safe["top_industries"]) == 3


def test_chat_followup_stats_advice_disclaimer_and_prediction():
    summary = AIChatPrevSummary(
        total=12,
        avg_pct=2.35,
        top_industries=[{"name": "半导体", "count": 5}],
        symbols=[
            {"symbol": "600519", "name": "贵州茅台", "pct": 4.2},
            {"symbol": "000858", "name": "五粮液", "pct": 3.5},
        ],
    )
    # unsupported stats follow-up -> deterministic objective explain
    u_llm = FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持"}')
    u_out = run(AIQueryService(u_llm, FakeCK(), FakeCache()).chat("刚才哪个行业最多？对比前两只", prev_summary=summary))
    assert u_out["condition"] == {"type": "UNKNOWN", "mode": "explain"}
    assert "半导体" in u_out["explain"] and "贵州茅台" in u_out["explain"] and "不构成任何投资建议" in u_out["explain"]

    # advice-bearing explain -> stripped and replaced
    a_llm = FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"建议买入贵州茅台，目标价2000元"}')
    a_out = run(AIQueryService(a_llm, FakeCK(), FakeCache()).chat("对比前两只", prev_summary=summary))
    assert "建议买入" not in a_out["explain"] and "不构成任何投资建议" in a_out["explain"]

    # clean explain -> disclaimer appended
    c_llm = FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"上一轮共 12 只，行业最多为半导体（5只）。"}')
    c_out = run(AIQueryService(c_llm, FakeCK(), FakeCache()).chat("刚才哪个行业最多", prev_summary=summary))
    assert c_out["explain"].endswith("不构成任何投资建议。")

    # prediction question stays unsupported
    p_llm = FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不预测涨跌"}')
    p_out = run(AIQueryService(p_llm, FakeCK(), FakeCache()).chat("这批票明天会涨吗", prev_summary=summary))
    assert p_out["condition"] == {"type": "UNKNOWN", "mode": "unsupported"}
