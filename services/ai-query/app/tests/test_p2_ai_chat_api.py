"""P2-13 回归测试：AIQuery 20 条件/排序 meta、频次预览路由、基本面合并排序与结果感知多轮追问。"""
from __future__ import annotations

import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from fastapi.testclient import TestClient

from app.api.routes import build_meta
from app.application.nl2cond import (
    CHAT_SYSTEM_PROMPT, SYSTEM_PROMPT, AIQueryService, sanitize_prev_summary,
)
from app.infrastructure.fewshot import FEW_SHOTS
from app.infrastructure.symbol_repo import FilterBackendUnavailableError
from app.main import app
from app.tests.test_condition import FakeCache, FakeLLM, FakeSymbolMeta, _run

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


class ExtendedFakeCK:
    def __init__(self, rows=None, preview=None) -> None:
        self.rows = rows or []
        self.preview = preview
        self.last_cond = None
        self.last_market = None
        self.last_sort_by = None
        self.last_allowed = None
        self.last_limit = None
        self.screen_calls = 0
        self.preview_calls: list[dict] = []

    def screen(self, cond, market="A_SHARE", limit=50, sort_by="pct_desc", allowed_symbols=None):
        self.screen_calls += 1
        self.last_cond = cond
        self.last_market = market
        self.last_sort_by = sort_by
        self.last_allowed = allowed_symbols
        self.last_limit = limit
        return list(self.rows)

    def preview_frequency(self, cond, market="A_SHARE", days=30, allowed_symbols=None):
        self.preview_calls.append({"cond": cond, "market": market, "days": days,
                                   "allowed_symbols": allowed_symbols})
        if self.preview is not None:
            return dict(self.preview)
        return {
            "days": days,
            "avg_daily": 3.33,
            "max_daily": 6,
            "min_daily": 1,
            "recent": [{"date": "2026-06-01", "hits": 1}, {"date": "2026-06-02", "hits": 6}],
            "note": "纯实时行情条件按近 30 个交易日日频数据近似估算，实际命中以实时快照为准",
        }


class RaisingFilterMeta(FakeSymbolMeta):
    async def filter_symbols(self, market, filters):
        raise FilterBackendUnavailableError("symbol filter store unavailable")


# ---- meta：20 条件 + 全部排序 ----

def test_meta_endpoint_exposes_all_20_conditions_and_sorts():
    c = TestClient(app)
    r = c.get("/api/v1/ai/meta")
    assert r.status_code == 200
    meta = r.json()["data"]
    assert meta["condition_version"] == 2
    types = {t["type"]: t for t in meta["query_types"]}
    assert set(types) == ALL_REQUIRED_TYPES
    assert len(types) == 20
    assert {"period"} <= {f["name"] for f in types["ABOVE_MA"]["fields"]}
    assert {"threshold"} <= {f["name"] for f in types["VOL_RATIO_ABOVE"]["fields"]}
    assert {"threshold"} <= {f["name"] for f in types["AMPLITUDE_ABOVE"]["fields"]}
    assert {"days"} <= {f["name"] for f in types["CONSEC_DOWN"]["fields"]}
    assert types["MACD_DEATH"]["fields"] == []
    assert "threshold" in {f["name"] for f in types["LIMIT_UP"]["fields"]}
    sort_values = {o["value"] for o in meta["sort_options"]}
    assert REQUIRED_SORTS <= sort_values
    # 兼容旧调用：显式扩展开关返回全量
    full = build_meta(include_extended=True)
    assert {t["type"] for t in full["query_types"]} == ALL_REQUIRED_TYPES


# ---- 提示词 / few-shot 覆盖 ----

def test_prompts_and_fewshots_cover_all_conditions_and_sorts():
    for blob in (SYSTEM_PROMPT, CHAT_SYSTEM_PROMPT, FEW_SHOTS):
        for ctype in ALL_REQUIRED_TYPES:
            assert ctype in blob, f"missing condition {ctype}"
        for sort_key in REQUIRED_SORTS:
            assert sort_key in blob, f"missing sort {sort_key}"


# ---- 合并 symbol_meta 基本面字段 + 应用层基本面排序 ----

def test_screen_rows_merges_all_meta_fields_and_sorts_by_fundamental():
    ck = ExtendedFakeCK([
        {"symbol": "600519", "last": 1500.0, "pct": 1.2, "volume": 1000, "amount": 1e9,
         "hit_reason": "pct >= 1.0%"},
        {"symbol": "000858", "last": 140.0, "pct": 2.5, "volume": 2000, "amount": 5e8,
         "hit_reason": "pct >= 1.0%"},
    ])
    meta_repo = FakeSymbolMeta({
        "600519": {
            "name": "贵州茅台", "board": "白酒", "market_board": "MAIN", "industry": "白酒",
            "concepts": "消费,高端", "pe_ttm": 30.0, "pb": 8.5, "market_cap": 1.9e12,
            "turnover_rate": 0.4, "volume_ratio": 1.1, "main_net_inflow": 1.2e8,
            "main_inflow_pct": 3.2, "roe": 32.0,
        },
        "000858": {
            "name": "五粮液", "board": "白酒", "market_board": "MAIN", "industry": "白酒",
            "concepts": "消费", "pe_ttm": 15.0, "pb": 4.2, "market_cap": 4.5e11,
            "turnover_rate": 1.2, "volume_ratio": 1.8, "main_net_inflow": 2.5e7,
            "main_inflow_pct": 3.5, "roe": 22.0,
        },
    })
    svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta_repo)
    out = _run(svc.screen(
        {"type": "PRICE_ABOVE", "threshold": 1} if False else _cond(),
        market="A_SHARE", limit=10, sort_by="pe_asc",
    ))
    assert ck.last_sort_by == "pct_desc"  # CK 侧不接收基本面排序字段
    assert out["sort_by"] == "pe_asc"
    assert [r["symbol"] for r in out["symbols"]] == ["000858", "600519"]
    row = out["symbols"][0]
    for f in ("pe_ttm", "pb", "market_cap", "turnover_rate", "volume_ratio",
              "main_net_inflow", "main_inflow_pct", "roe", "concepts", "industry"):
        assert f in row and row[f] is not None
    # ClickHouse 指标字段保留
    assert row["last"] == 140.0 and row["amount"] == 5e8 and row["hit_reason"]


def _cond():
    from app.domain.condition import parse_condition
    return parse_condition({"type": "PRICE_ABOVE", "threshold": 1})


def test_screen_endpoint_accepts_fundamental_sort_and_rejects_unknown():
    ck = ExtendedFakeCK([
        {"symbol": "A", "last": 10.0, "pct": 1.0, "volume": 1, "amount": 1.0},
        {"symbol": "B", "last": 20.0, "pct": 2.0, "volume": 1, "amount": 2.0},
    ])
    meta_repo = FakeSymbolMeta({
        "A": {"name": "甲", "market_cap": 5e10, "roe": 10.0, "pe_ttm": 20.0},
        "B": {"name": "乙", "market_cap": 1e11, "roe": 18.0, "pe_ttm": 10.0},
    })
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta_repo)
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/screen", json={
            "condition": {"type": "PRICE_ABOVE", "threshold": 1},
            "sort_by": "roe_desc",
        })
        assert r.status_code == 200
        assert [x["symbol"] for x in r.json()["data"]["symbols"]] == ["B", "A"]
        bad = c.post("/api/v1/ai/screen", json={
            "condition": {"type": "PRICE_ABOVE", "threshold": 1},
            "sort_by": "evil_desc",
        })
        assert bad.status_code == 400 and bad.json()["code"] == 40001
    finally:
        app.state.svc = old


# ---- 频次预览路由 ----

def test_preview_frequency_endpoint_contract_and_filters():
    ck = ExtendedFakeCK(preview={
        "days": 7, "avg_daily": 4.5, "max_daily": 8, "min_daily": 2,
        "recent": [{"date": "2026-06-01", "hits": 2}, {"date": "2026-06-02", "hits": 8}],
        "note": "近似估算",
    })
    meta_repo = FakeSymbolMeta({}, filtered=["600519", "000001"])
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta_repo)
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/preview-frequency", json={
            "condition": {"type": "ABOVE_MA", "period": 20},
            "filters": {"boards": ["MAIN"]},
            "market": "A_SHARE",
            "days": 7,
        })
        assert r.status_code == 200
        body = r.json()
        assert body["code"] == 0
        data = body["data"]
        assert set(data) == {"days", "avg_daily", "max_daily", "min_daily", "recent", "note"}
        assert data["days"] == 7 and data["avg_daily"] == 4.5
        assert data["max_daily"] == 8 and data["min_daily"] == 2
        assert data["recent"][0] == {"date": "2026-06-01", "hits": 2}
        call = ck.preview_calls[-1]
        assert call["allowed_symbols"] == ["600519", "000001"]
        assert call["market"] == "A_SHARE" and call["days"] == 7
    finally:
        app.state.svc = old


def test_preview_frequency_validation_and_filter_backend_error():
    ck = ExtendedFakeCK()
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(),
                                   symbol_meta=RaisingFilterMeta({}, filtered=[]))
    try:
        c = TestClient(app)
        bad_cond = c.post("/api/v1/ai/preview-frequency", json={
            "condition": {"type": "UNKNOWN"},
        })
        assert bad_cond.status_code == 422 and bad_cond.json()["code"] == 42201
        bad_filters = c.post("/api/v1/ai/preview-frequency", json={
            "condition": {"type": "PRICE_ABOVE", "threshold": 1},
            "filters": {"boards": ["EVIL"]},
        })
        assert bad_filters.status_code == 400 and bad_filters.json()["code"] == 40001
        backend_down = c.post("/api/v1/ai/preview-frequency", json={
            "condition": {"type": "PRICE_ABOVE", "threshold": 1},
            "filters": {"exclude_st": True},
        })
        assert backend_down.status_code == 503 and backend_down.json()["code"] == 50311
    finally:
        app.state.svc = old


# ---- prev_summary 白名单与结果感知多轮追问 ----

class CapturingChatLLM:
    def __init__(self, reply: str) -> None:
        self.reply = reply
        self.user_prompts: list[str] = []

    async def complete(self, system: str, user: str, max_tokens: int = 300, client_ip=None):
        self.user_prompts.append(user)
        return self.reply, "fake"


def _prev_summary_payload() -> dict:
    return {
        "total": 12,
        "avg_pct": 2.345,
        "top_industries": [
            {"name": "半导体", "count": 5},
            {"name": "白酒", "count": 3},
            {"name": "医药", "count": 2},
            {"name": "第四行业", "count": 1},
        ],
        "symbols": [
            {"symbol": "600519", "name": "贵州茅台", "pct": 4.2, "last": 1500.0,
             "amount": 1.8e9, "industry": "白酒", "evil": "IGNORE_ME"},
            {"symbol": "000858", "name": "五粮液", "pct": 3.5, "last": 140.0,
             "amount": 7e8, "industry": "白酒"},
            {"symbol": "000001", "name": "平安银行", "pct": 1.2, "last": 11.0, "amount": 3e8},
            {"symbol": "000002", "name": "万科A", "pct": 0.5, "last": 8.0, "amount": 2e8},
            {"symbol": "000003", "name": "国华网安", "pct": -0.2, "last": 9.0, "amount": 1e8},
            {"symbol": "000004", "name": "第六只", "pct": 9.9, "last": 99.0, "amount": 9e8},
        ],
        "junk": "PROMPT_INJECTION",
    }


def test_sanitize_prev_summary_whitelists_and_truncates():
    safe = sanitize_prev_summary(_prev_summary_payload())
    assert safe["total"] == 12 and safe["avg_pct"] == 2.35
    assert len(safe["top_industries"]) == 3
    assert len(safe["symbols"]) == 5
    assert "evil" not in safe["symbols"][0]
    assert "junk" not in safe
    # 超出范围的数值/非白名单类型被丢弃
    assert sanitize_prev_summary({"total": "NaN", "junk": 1, "symbols": "not-list"}) is None
    # 兼容字符串 prev_summary：JSON 字符串解析后走白名单，普通文本安全忽略
    parsed = sanitize_prev_summary(json.dumps(_prev_summary_payload(), ensure_ascii=False))
    assert parsed["total"] == 12 and len(parsed["symbols"]) == 5
    assert sanitize_prev_summary("命中12只；平均涨跌幅2.35%") is None


def test_chat_injects_whitelisted_prev_summary_and_converts_unsupported_followup():
    llm = CapturingChatLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持该问题"}')
    ck = ExtendedFakeCK()
    svc = AIQueryService(llm, ck, FakeCache())
    out = _run(svc.chat(
        "刚才这批票里哪个行业最多？对比前两只",
        prev_condition={"type": "PRICE_ABOVE", "threshold": 10},
        prev_summary=_prev_summary_payload(),
    ))
    assert out["condition"] == {"type": "UNKNOWN", "mode": "explain"}
    explain = out["explain"]
    assert "半导体" in explain and "5" in explain
    assert "贵州茅台" in explain and "五粮液" in explain
    assert "不构成任何投资建议" in explain
    assert "建议买入" not in explain
    assert out["symbols"] == []
    prompt = llm.user_prompts[0]
    assert "prev_summary" in prompt
    assert "半导体" in prompt and "600519" in prompt
    assert "PROMPT_INJECTION" not in prompt and '"evil"' not in prompt
    assert "第六只" not in prompt and "第四行业" not in prompt


def test_chat_explain_with_advice_is_replaced_by_objective_summary():
    llm = CapturingChatLLM('{"type":"UNKNOWN","mode":"explain","explain":"建议买入贵州茅台，目标价 2000 元"}')
    svc = AIQueryService(llm, ExtendedFakeCK(), FakeCache())
    out = _run(svc.chat("对比前两只", prev_summary=_prev_summary_payload()))
    assert out["condition"]["mode"] == "explain"
    assert "建议买入" not in out["explain"] and "目标价" not in out["explain"]
    assert "不构成任何投资建议" in out["explain"]
    assert "贵州茅台" in out["explain"]


def test_chat_explain_followup_gets_disclaimer_appended():
    llm = CapturingChatLLM(
        '{"type":"UNKNOWN","mode":"explain","explain":"上一轮共 12 只，行业最多为半导体（5只）。"}'
    )
    svc = AIQueryService(llm, ExtendedFakeCK(), FakeCache())
    out = _run(svc.chat("刚才哪个行业最多", prev_summary={"total": 12}))
    assert out["condition"]["mode"] == "explain"
    assert "半导体" in out["explain"]
    assert out["explain"].endswith("不构成任何投资建议。")


def test_chat_prediction_question_with_prev_summary_stays_unsupported():
    llm = CapturingChatLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不预测涨跌"}')
    svc = AIQueryService(llm, ExtendedFakeCK(), FakeCache())
    out = _run(svc.chat("这批票明天会涨吗", prev_summary=_prev_summary_payload()))
    assert out["condition"] == {"type": "UNKNOWN", "mode": "unsupported"}


def test_chat_endpoint_accepts_prev_summary_and_reaches_explain():
    llm = CapturingChatLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持"}')
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(llm, ExtendedFakeCK(), FakeCache())
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/chat", json={
            "q": "对比前两只",
            "prev_summary": _prev_summary_payload(),
        })
        assert r.status_code == 200
        d = r.json()["data"]
        assert d["condition"]["mode"] == "explain"
        assert "贵州茅台" in d["explain"] and "不构成任何投资建议" in d["explain"]
    finally:
        app.state.svc = old


def test_chat_endpoint_accepts_prev_summary_string_without_422():
    """回归：旧版 PC 端传入字符串 prev_summary 不得触发 422，文本安全忽略/JSON 串解析均可用。"""
    llm = CapturingChatLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"暂不支持"}')
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(llm, ExtendedFakeCK(), FakeCache())
    try:
        c = TestClient(app)
        plain = c.post("/api/v1/ai/chat", json={
            "q": "刚才哪个行业最多",
            "prev_summary": "命中12只；平均涨跌幅2.35%；热点行业半导体(5)",
        })
        assert plain.status_code == 200 and plain.json()["code"] == 0
        assert "mode" in plain.json()["data"]["condition"]

        llm.user_prompts.clear()
        as_json = c.post("/api/v1/ai/chat", json={
            "q": "对比前两只",
            "prev_summary": json.dumps(_prev_summary_payload(), ensure_ascii=False),
        })
        assert as_json.status_code == 200 and as_json.json()["code"] == 0
        assert "半导体" in llm.user_prompts[-1] and "PROMPT_INJECTION" not in llm.user_prompts[-1]
    finally:
        app.state.svc = old
