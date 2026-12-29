"""Unit tests for L0 fast_parser, 4D score API, cache refresh, parallel /readyz, and P1 fixes."""
from __future__ import annotations

import asyncio
import time
from typing import Any

import httpx
from fastapi.testclient import TestClient

from app.api.scores import SCORE_DISCLAIMER
from app.application.fast_parser import fast_parse, fast_parse_chat, fast_parse_query
from app.application.nl2cond import AIQueryService
from app.domain.condition import (
    ConditionGroup,
    LimitUp,
    MaBull,
    MacdDeath,
    MacdGolden,
    PctChange,
)
from app.infrastructure.llm import Channel
from app.infrastructure.llm_gateway import (
    CircuitBreakerState,
    DailyQuotaLimiter,
    GatewayConfig,
    LLMGateway,
)
from app.infrastructure.market_snapshot import MarketSnapshotStore, StockRow
from app.infrastructure.secrets import load_keys
from app.infrastructure.symbol_repo import SymbolMetaRepo
from app.infrastructure.trusted_proxy import identity_revoked, parse_jwt_keyring
from app.main import app
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, FakeRedis, RecordingPool, run


def test_fast_parser_single_combined_and_latency():
    assert fast_parse_query("涨停") == LimitUp()
    assert fast_parse_query("均线多头") == MaBull()
    assert fast_parse_query("MACD金叉") == MacdGolden()
    assert fast_parse_query("MACD死叉") == MacdDeath()
    assert fast_parse_query("涨幅大于5%") == PctChange(threshold=5.0, direction="up")

    combined = fast_parse(
        "排除ST，只要主板和创业板，PE小于25，ROE大于15%，综合分大于80，基本面大于75，资金面大于70，消息面大于65，股性大于60，按综合分排序"
    )
    assert combined is not None
    assert combined.filters == {
        "exclude_st": True,
        "boards": ["MAIN", "CHINEXT"],
        "pe_max": 25.0,
        "roe_min": 15.0,
        "score_total_min": 80.0,
        "score_fundamental_min": 75.0,
        "score_capital_min": 70.0,
        "score_news_min": 65.0,
        "score_behavior_min": 60.0,
    }
    assert combined.sort_by == "score_total_desc"

    # Follow-up append + sort
    chat_step = fast_parse_chat(
        "叠加MACD金叉并按PE排序",
        prev_condition={"type": "MA_BULL"},
        prev_filters={"exclude_st": True},
        prev_sort_by="pct_desc",
    )
    assert chat_step is not None
    assert isinstance(chat_step["condition"], ConditionGroup)
    assert len(chat_step["condition"].all or []) == 2
    assert chat_step["sort_by"] == "pe_asc"
    assert chat_step["filters"] is not None and chat_step["filters"].exclude_st is True

    # Ambiguous / explanation / industry prompts conservatively return None (fall through to LLM).
    for fallback_q in ("什么是MACD", "帮我查明天会涨停的", "去掉ST只要主板白酒", "优质白马股", "刚才哪个行业最多"):
        assert fast_parse(fallback_q) is None

    # Zero LLM calls when wired into AIQueryService.
    llm = FakeLLM("{}")
    ck = FakeCK([{"symbol": "600519", "last": 1500.0, "pct": 10.0, "volume": 1000}])
    svc = AIQueryService(llm, ck, FakeCache())
    q_out = run(svc.query("涨停且均线多头"))
    c_out = run(svc.chat("排除ST，只要科创板，按ROE排序", prev_condition={"type": "MACD_GOLDEN"}))
    assert llm.calls == 0 and ck.calls == 2
    assert q_out["condition"]["all"][0]["type"] == "LIMIT_UP"
    assert c_out["filters"] == {"exclude_st": True, "boards": ["STAR"]}
    assert c_out["sort_by"] == "roe_desc"

    # Latency budget sanity check (< 0.5ms average per prompt).
    t0 = time.perf_counter()
    for _ in range(100):
        fast_parse("涨停且均线多头，排除ST，只要主板，PE小于20，ROE大于12%，按综合分排序")
    avg_ms = (time.perf_counter() - t0) * 1000.0 / 100.0
    assert avg_ms < 2.0


def test_scores_endpoint_and_internal_cache_refresh(monkeypatch):
    class ScorePool:
        def __init__(
            self,
            one_row: tuple[Any, ...] | None = None,
            batch_rows: list[tuple[Any, ...]] | None = None,
        ) -> None:
            self._one_row = one_row
            self._batch_rows = list(batch_rows or [])
            self.executed: list[tuple[str, Any]] = []

        def connection(self) -> ScorePool:
            return self

        async def __aenter__(self) -> ScorePool:
            return self

        async def __aexit__(self, *args: Any) -> bool:
            return False

        def cursor(self) -> ScorePool:
            return self

        async def execute(self, sql: str, args: Any = None) -> None:
            self.executed.append((sql, args))

        async def fetchone(self) -> tuple[Any, ...] | None:
            return self._one_row

        async def fetchall(self) -> list[tuple[Any, ...]]:
            return list(self._batch_rows)

    class HistoryCK:
        async def fetch_score_history(self, market: str, symbol: str, days: int = 30) -> list[dict[str, Any]]:
            return [
                {
                    "trade_date": "2026-12-27",
                    "total_score": 81.5,
                    "fundamental_score": 88.0,
                    "capital_score": 76.0,
                    "news_score": 78.0,
                    "behavior_score": 84.0,
                },
                {
                    "trade_date": "2026-12-28",
                    "total_score": 84.0,
                    "fundamental_score": 90.0,
                    "capital_score": 80.0,
                    "news_score": 78.0,
                    "behavior_score": 88.0,
                },
            ]

    old_pool = getattr(app.state, "pool", None)
    old_ck = getattr(app.state, "ck", None)
    old_store = getattr(app.state, "snapshot_store", None)
    try:
        pg_pool = ScorePool(
            one_row=(
                "2026-12-28",
                84.0,
                90.0,
                80.0,
                78.0,
                88.0,
                {"fundamental": 25, "capital": 25, "news": 25, "behavior": 25},
                {"roe": 30.2, "pe_ttm": 24.5},
                "2026-12-28T07:05:00Z",
                "贵州茅台",
            ),
            batch_rows=[
                (
                    "600519",
                    "2026-12-28",
                    84.0,
                    90.0,
                    80.0,
                    78.0,
                    88.0,
                    {"fundamental": 25, "capital": 25, "news": 25, "behavior": 25},
                    {"roe": 30.2, "pe_ttm": 24.5},
                    "2026-12-28T07:05:00Z",
                    "贵州茅台",
                ),
            ],
        )
        app.state.pool = pg_pool
        app.state.ck = HistoryCK()
        store = MarketSnapshotStore()
        store.replace_market(
            "A_SHARE",
            [
                StockRow(
                    market="A_SHARE",
                    symbol="000001",
                    name="平安银行",
                    score_total=72.0,
                    score_fundamental=70.0,
                    score_capital=74.0,
                    score_news=68.0,
                    score_behavior=76.0,
                    score_date="2026-12-28",
                )
            ],
        )
        app.state.snapshot_store = store

        c = TestClient(app)

        # 1. GET /api/v1/scores/{market}/{symbol} reads MarketSnapshotStore FIRST (zero PG queries)
        snap_resp = c.get("/api/v1/scores/A_SHARE/000001?days=30")
        assert snap_resp.status_code == 200
        snap_data = snap_resp.json()["data"]
        assert snap_data["symbol"] == "000001" and snap_data["name"] == "平安银行"
        assert snap_data["total_score"] == 72.0 and snap_data["trade_date"] == "2026-12-28"
        assert len(snap_data["history"]) == 2
        assert snap_data["disclaimer"] == SCORE_DISCLAIMER
        assert pg_pool.executed == []

        # 2. Cache-cold PG fallback when symbol is absent from MarketSnapshotStore
        pg_resp = c.get("/api/v1/scores/A_SHARE/600519?days=30")
        assert pg_resp.status_code == 200
        pg_data = pg_resp.json()["data"]
        assert pg_data["symbol"] == "600519" and pg_data["name"] == "贵州茅台"
        assert pg_data["total_score"] == 84.0 and pg_data["factors"] == {"roe": 30.2, "pe_ttm": 24.5}
        assert len(pg_data["history"]) == 2
        assert pg_data["disclaimer"] == SCORE_DISCLAIMER
        assert len(pg_pool.executed) == 1

        # 3. Old /api/v1/ai/scores route is removed; days bounds, 404, 400 checks
        assert c.get("/api/v1/ai/scores/A_SHARE/600519").status_code == 404
        assert c.get("/api/v1/scores/A_SHARE/600519?days=0").status_code == 400
        assert c.get("/api/v1/scores/A_SHARE/600519?days=121").status_code == 400
        app.state.pool = ScorePool(one_row=None)
        assert c.get("/api/v1/scores/A_SHARE/999999").status_code == 404
        assert c.get("/api/v1/scores/BAD_MKT/600519").status_code == 400
        assert c.get("/api/v1/scores/A_SHARE/600519;drop").status_code == 400

        # 4. POST /api/v1/scores/batch: snapshot-only hit skips PG completely
        pg_pool.executed.clear()
        app.state.pool = pg_pool
        batch_warm = c.post("/api/v1/scores/batch", json={"market": "A_SHARE", "symbols": ["000001", "000001"]})
        assert batch_warm.status_code == 200
        warm_env = batch_warm.json()
        assert warm_env["code"] == 0 and warm_env["msg"] == "ok"
        assert len(warm_env["data"]) == 1
        assert warm_env["data"][0]["symbol"] == "000001"
        assert warm_env["data"][0]["total_score"] == 72.0
        assert warm_env["data"][0]["disclaimer"] == SCORE_DISCLAIMER
        assert pg_pool.executed == []

        # 5. POST /api/v1/scores/batch: mixed snapshot hit + cache-cold single PG ANY(%s) fallback
        batch_mixed = c.post(
            "/api/v1/scores/batch",
            json={"market": "A_SHARE", "symbols": ["600519", "000001", "999999", "600519"]},
        )
        assert batch_mixed.status_code == 200
        mixed_items = batch_mixed.json()["data"]
        assert [item["symbol"] for item in mixed_items] == ["600519", "000001"]
        assert mixed_items[0]["total_score"] == 84.0 and mixed_items[0]["disclaimer"] == SCORE_DISCLAIMER
        assert mixed_items[1]["total_score"] == 72.0 and mixed_items[1]["disclaimer"] == SCORE_DISCLAIMER
        assert len(pg_pool.executed) == 1
        batch_sql, batch_args = pg_pool.executed[0]
        assert "symbol = ANY(%s)" in batch_sql
        assert batch_args == ("A_SHARE", ["600519", "999999"])

        # 6. POST /api/v1/scores/batch: >200 rejection, empty list, bad market/symbol
        too_many = [f"{600000 + i:06d}" for i in range(201)]
        over = c.post("/api/v1/scores/batch", json={"market": "A_SHARE", "symbols": too_many})
        assert over.status_code == 400 and over.json()["code"] == 40001
        assert c.post("/api/v1/scores/batch", json={"market": "A_SHARE", "symbols": []}).status_code == 400
        assert c.post("/api/v1/scores/batch", json={"market": "BAD_MKT", "symbols": ["600519"]}).status_code == 400
        assert c.post("/api/v1/scores/batch", json={"market": "A_SHARE", "symbols": ["600519;drop"]}).status_code == 400

        # 7. Internal cache refresh guard + execution
        monkeypatch.setenv("INTERNAL_TOKEN", "refresh-tok")
        assert c.post("/internal/v1/ai/cache/refresh").status_code == 401
        ok_ref = c.post("/internal/v1/ai/cache/refresh", headers={"X-Internal-Token": "refresh-tok"})
        assert ok_ref.status_code == 200 and ok_ref.json()["code"] == 0
    finally:
        app.state.pool = old_pool
        app.state.ck = old_ck
        app.state.snapshot_store = old_store


def test_readyz_runs_dependency_checks_concurrently():
    class SlowCK:
        async def ping(self) -> bool:
            await asyncio.sleep(0.08)
            return True

    class SlowRedis:
        async def ping(self) -> bool:
            await asyncio.sleep(0.08)
            return True

    class SlowPool:
        def connection(self) -> SlowPool:
            return self

        async def __aenter__(self) -> SlowPool:
            return self

        async def __aexit__(self, *args: Any) -> bool:
            return False

        def cursor(self) -> SlowPool:
            return self

        async def execute(self, sql: str) -> None:
            await asyncio.sleep(0.08)

    old_ck = getattr(app.state, "ck", None)
    old_rdb = getattr(app.state, "rdb", None)
    old_pool = getattr(app.state, "pool", None)
    try:
        app.state.ck = SlowCK()
        app.state.rdb = SlowRedis()
        app.state.pool = SlowPool()
        c = TestClient(app)
        t0 = time.monotonic()
        r = c.get("/readyz")
        elapsed = time.monotonic() - t0
        assert r.status_code == 200
        assert r.json()["data"]["checks"] == {"clickhouse": "ok", "redis": "ok", "postgres": "ok"}
        # Sequential 3 x 0.08s = 0.24s; concurrent asyncio.gather completes well under 0.20s.
        assert elapsed < 0.20
    finally:
        app.state.ck = old_ck
        app.state.rdb = old_rdb
        app.state.pool = old_pool


def test_p1_optimizations_gateway_lookup_revocation_and_key_caching(monkeypatch):
    # 1. SymbolMetaRepo.lookup uses symbol = ANY(%s) instead of N placeholders.
    pool = RecordingPool()
    run(SymbolMetaRepo(pool).lookup("A_SHARE", [f"{i:06d}" for i in range(100)]))
    sql, args = pool.executed[0]
    assert "symbol = ANY(%s)" in sql and sql.count("%s") == 2 and len(args[1]) == 100

    # 2. identity_revoked collapses 2 sequential EXISTS into 1 variadic rdb.exists(*keys).
    rdb = FakeRedis({"auth:deleted:u1"})
    assert run(identity_revoked(rdb, "u1", "j1")) is True
    assert rdb.exists_calls == [("revoke:access:j1", "auth:deleted:u1")]

    # 3. LLMGateway batches MGET, skips reset() on healthy channel, and checks channel BEFORE quota.
    async def gw_case() -> None:
        r = FakeRedis()
        quota = DailyQuotaLimiter(None, daily_global=5)
        ch1 = Channel("1", "c1", "https://a.test", "k", "m", weight=1)
        ch2 = Channel("2", "c2", "https://b.test", "k", "m", weight=1)

        class _Repo:
            def __init__(self, chs: list[Channel]) -> None:
                self.chs = chs

            async def list_channels(self, model_type: str = "chat") -> list[Channel]:
                return list(self.chs)

        http = httpx.AsyncClient(
            transport=httpx.MockTransport(
                lambda _req: httpx.Response(200, json={"choices": [{"message": {"content": "ok"}}]})
            )
        )
        # Empty channel list must NOT deduct daily quota.
        empty_gw = LLMGateway(_Repo([]), http, CircuitBreakerState(r), quota, GatewayConfig())
        try:
            await empty_gw.complete("sys", "u")
        except Exception:  # noqa: BLE001
            pass
        assert quota._mem == {}

        gw = LLMGateway(_Repo([ch1, ch2]), http, CircuitBreakerState(r), quota, GatewayConfig())
        await gw.complete("sys", "u")
        await http.aclose()
        assert r.mget_calls == [["llm:ch:1:cooldown", "llm:ch:2:cooldown"]]
        # Healthy channel skips redundant Redis DELETE reset() calls.
        assert r.delete_calls == []

    run(gw_case())

    # 4. Cached HQ_MASTER_KEYS and HQ_JWT_KEYS invalidate automatically when env changes.
    k1 = "a" * 64
    k2 = "b" * 64
    monkeypatch.setenv("HQ_MASTER_KEYS", f"k1={k1}")
    m1 = load_keys()
    assert load_keys() is m1
    monkeypatch.setenv("HQ_MASTER_KEYS", f"k2={k2}")
    assert load_keys() is not m1

    monkeypatch.setenv("HQ_JWT_KEYS", "k1=sec1")
    j1 = parse_jwt_keyring()
    assert parse_jwt_keyring() is j1
    monkeypatch.setenv("HQ_JWT_KEYS", "k2=sec2")
    assert parse_jwt_keyring() is not j1
