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


class RaisingMeta(FakeSymbolMeta):
    async def filter_symbols(self, market: str, filters):
        raise FilterBackendUnavailableError("symbol filter store unavailable")


def test_meta_contract_canonical_20_types_and_bounds():
    meta = build_meta()
    assert meta["condition_version"] == 2
    types = {t["type"]: t for t in meta["query_types"]}
    assert set(types) == ALL_REQUIRED_TYPES
    assert types["AMPLITUDE_ABOVE"]["rule_type"] == "INDICATOR"
    assert types["LIMIT_UP"]["rule_type"] == "INDICATOR"
    assert types["RSI_BELOW"]["fields"][0]["lt"] == 100
    assert types["RSI_ABOVE"]["fields"][0]["lt"] == 100
    assert len(meta["sort_options"]) == 16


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


def test_parse_screen_preview_and_validation_envelopes():
    ck = FakeCK([{"symbol": "600519", "last": 1500.0, "pct": 3.2, "volume": 10000}])
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(
        FakeLLM('{"type":"AMOUNT_ABOVE","threshold":100000000}'),
        ck,
        FakeCache(),
        symbol_meta=FakeSymbolMeta({"600519": {"name": "贵州茅台"}}, filtered=["600519"]),
    )
    try:
        c = TestClient(app)
        assert c.post("/api/v1/ai/parse", json={"q": "成交额超过1亿"}).status_code == 200
        assert ck.calls == 0

        r = c.post("/api/v1/ai/screen", json={"condition": {"all": [123]}})
        assert r.status_code == 400 and r.json()["code"] == 40001

        prev = c.post("/api/v1/ai/preview-frequency", json={"condition": {"type": "ABOVE_MA", "period": 20}})
        assert prev.status_code == 200 and prev.json()["code"] == 0

        # Raw string prev_summary must be rejected with 400 unified envelope
        bad_chat = c.post("/api/v1/ai/chat", json={"q": "对比", "prev_summary": "raw string"})
        assert bad_chat.status_code == 400 and bad_chat.json()["code"] == 40001

        assert c.post("/api/v1/ai/query", json={"q": ""}).json()["code"] == 40001
    finally:
        app.state.svc = old


def test_filter_backend_unavailable_returns_50311():
    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), FakeCK(), FakeCache(), symbol_meta=RaisingMeta())
    try:
        c = TestClient(app)
        r = c.post(
            "/api/v1/ai/screen",
            json={"condition": {"type": "PRICE_ABOVE", "threshold": 10}, "filters": {"exclude_st": True}},
        )
        assert r.status_code == 503
        assert r.json() == {"code": 50311, "msg": "symbol filter store unavailable"}
    finally:
        app.state.svc = old
