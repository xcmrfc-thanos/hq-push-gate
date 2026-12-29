"""Unit tests for FastAPI routes, readiness probe, meta contract, and error envelopes."""
from __future__ import annotations

from fastapi.testclient import TestClient

from app.api.routes import build_meta
from app.application.nl2cond import AIQueryService
from app.infrastructure.symbol_repo import FilterBackendUnavailableError
from app.main import app
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, FakeSymbolMeta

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


class RaisingMeta(FakeSymbolMeta):
    async def filter_symbols(self, market: str, filters):
        raise FilterBackendUnavailableError("symbol filter store unavailable")


def test_meta_contract_canonical_20_types_sorts_and_bounds():
    meta = build_meta()
    assert meta["condition_version"] == 2
    assert meta["groups"]["subscribable"] is True
    assert len(meta["filter_options"]["boards"]) == 4
    types = {t["type"]: t for t in meta["query_types"]}
    assert set(types) == ALL_REQUIRED_TYPES
    for name in ("VOLUME_ABOVE", "VOLUME_BELOW", "PCT_RANGE", "AMOUNT_ABOVE", "AMPLITUDE_ABOVE", "LIMIT_UP"):
        assert types[name]["rule_type"] == "INDICATOR"
    assert types["RSI_BELOW"]["fields"][0]["lt"] == 100
    assert types["RSI_ABOVE"]["fields"][0]["lt"] == 100
    assert {o["value"] for o in meta["sort_options"]} == REQUIRED_SORTS


def test_readyz_reports_ok_and_503_on_failed_dep():
    old_ck = getattr(app.state, "ck", None)
    old_rdb = getattr(app.state, "rdb", None)
    old_pool = getattr(app.state, "pool", None)
    try:
        app.state.ck = FakeCK()
        app.state.rdb = None
        app.state.pool = None
        c = TestClient(app)
        assert c.get("/readyz").status_code == 200

        class BrokenCK:
            async def ping(self) -> bool:
                return False

        app.state.ck = BrokenCK()
        r = c.get("/readyz")
        assert r.status_code == 503 and r.json()["code"] == 50300
    finally:
        app.state.ck = old_ck
        app.state.rdb = old_rdb
        app.state.pool = old_pool


def test_parse_screen_enrich_and_validation_envelopes():
    ck = FakeCK([{"symbol": "600519", "last": 1500.0, "pct": 3.2, "volume": 10000, "amount": 1.5e9}])
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(
        FakeLLM('{"type":"AMOUNT_ABOVE","threshold":100000000}'),
        ck,
        FakeCache(),
        symbol_meta=FakeSymbolMeta({"600519": {"name": "贵州茅台", "board": "主板"}}, filtered=["600519"]),
    )
    try:
        c = TestClient(app)
        p = c.post("/api/v1/ai/parse", json={"q": "成交额超过1亿"})
        assert p.status_code == 200 and ck.calls == 0

        s = c.post(
            "/api/v1/ai/screen",
            json={"condition": {"type": "AMOUNT_ABOVE", "threshold": 1e8}, "sort_by": "amount_desc"},
        )
        assert s.status_code == 200
        assert s.json()["data"]["symbols"][0]["name"] == "贵州茅台"

        bad_sort = c.post(
            "/api/v1/ai/screen",
            json={"condition": {"type": "PRICE_ABOVE", "threshold": 10}, "sort_by": "evil; DROP TABLE x"},
        )
        assert bad_sort.status_code == 400 and bad_sort.json()["code"] == 40001

        assert c.post("/api/v1/ai/screen", json={"condition": {"all": [123]}}).status_code == 400
        assert c.post("/api/v1/ai/screen", json={"condition": {"type": "UNKNOWN"}}).status_code == 422
        assert c.post("/api/v1/ai/query", json={"q": ""}).json()["code"] == 40001
    finally:
        app.state.svc = old


def test_chat_endpoint_multiturn_and_rejects_raw_prev_summary():
    reply = (
        '{"condition":{"all":[{"type":"PCT_CHANGE","threshold":3,"direction":"up"},{"type":"MA_BULL"}]},'
        '"filters":{"exclude_st":true,"boards":["MAIN"],"industries":["白酒"]},'
        '"sort_by":"amount_desc","changes":"已叠加均线多头"}'
    )
    ck = FakeCK(
        [
            {"symbol": "600519", "last": 1500.0, "pct": 4.2, "volume": 12000, "amount": 1.8e9},
            {"symbol": "000858", "last": 140.0, "pct": 3.5, "volume": 50000, "amount": 7.0e8},
        ]
    )
    meta = FakeSymbolMeta(
        {
            "600519": {"name": "贵州茅台", "industry": "白酒"},
            "000858": {"name": "五粮液", "industry": "白酒"},
        },
        filtered=["600519", "000858"],
    )
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM(reply), ck, FakeCache(), symbol_meta=meta)
    try:
        c = TestClient(app)
        r = c.post(
            "/api/v1/ai/chat",
            json={
                "q": "去掉ST只要主板白酒",
                "prev_condition": {"type": "PCT_CHANGE", "threshold": 3, "direction": "up"},
                "prev_summary": {"total": 2, "avg_pct": 3.85},
            },
        )
        assert r.status_code == 200
        d = r.json()["data"]
        assert d["sort_by"] == "amount_desc" and d["summary"]["total"] == 2
        assert d["summary"]["top_industries"][0] == {"name": "白酒", "count": 2}
        assert "不构成任何投资建议" in d["summary"]["disclaimer"]

        bad_chat = c.post("/api/v1/ai/chat", json={"q": "对比", "prev_summary": "raw string"})
        assert bad_chat.status_code == 400 and bad_chat.json()["code"] == 40001
        bad_prev = c.post("/api/v1/ai/chat", json={"q": "继续", "prev_condition": {"type": "EVIL"}})
        assert bad_prev.status_code == 400 and bad_prev.json()["code"] == 40001
    finally:
        app.state.svc = old


def test_preview_frequency_endpoint_and_filter_backend_unavailable():
    ck = FakeCK()
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=RaisingMeta())
    try:
        c = TestClient(app)
        ok = c.post("/api/v1/ai/preview-frequency", json={"condition": {"type": "ABOVE_MA", "period": 20}})
        assert ok.status_code == 200 and ok.json()["code"] == 0

        assert c.post("/api/v1/ai/preview-frequency", json={"condition": {"type": "UNKNOWN"}}).status_code == 422
        assert (
            c.post(
                "/api/v1/ai/preview-frequency",
                json={"condition": {"type": "PRICE_ABOVE", "threshold": 1}, "filters": {"boards": ["EVIL"]}},
            ).status_code
            == 400
        )
        down = c.post(
            "/api/v1/ai/preview-frequency",
            json={"condition": {"type": "PRICE_ABOVE", "threshold": 1}, "filters": {"exclude_st": True}},
        )
        assert down.status_code == 503 and down.json()["code"] == 50311
    finally:
        app.state.svc = old
