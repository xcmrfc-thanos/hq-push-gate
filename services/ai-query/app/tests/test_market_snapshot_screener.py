"""Unit tests for MarketSnapshotStore and InMemoryScreener (20 conditions, 4D weights, 21 sorts)."""
from __future__ import annotations

from typing import Any

from app.application.in_memory_screener import InMemoryScreener
from app.application.nl2cond import AIQueryService
from app.domain.condition import ScoreWeights, ScreenFilters, parse_condition
from app.domain.hit_reason import HitReasonFormatter
from app.infrastructure.market_snapshot import MarketSnapshotStore, StockRow
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, run


class _FakePipe:
    def __init__(self, hashes: dict[str, dict[str, str]], chunks: list[int]) -> None:
        self._hashes = hashes
        self._chunks = chunks
        self._keys: list[str] = []

    def hgetall(self, key: str) -> _FakePipe:
        self._keys.append(key)
        return self

    async def execute(self) -> list[dict[str, str]]:
        self._chunks.append(len(self._keys))
        return [dict(self._hashes.get(k, {})) for k in self._keys]


class _FakePipelineRedis:
    def __init__(self, hashes: dict[str, dict[str, str]]) -> None:
        self._hashes = hashes
        self.chunk_sizes: list[int] = []

    def pipeline(self, transaction: bool = False) -> _FakePipe:
        return _FakePipe(self._hashes, self.chunk_sizes)


class _WarmPool:
    def __init__(self, rows: list[tuple[Any, ...]]) -> None:
        self._rows = rows
        self.queries: list[str] = []

    def connection(self) -> _WarmPool:
        return self

    async def __aenter__(self) -> _WarmPool:
        return self

    async def __aexit__(self, *args: Any) -> bool:
        return False

    def cursor(self) -> _WarmPool:
        return self

    async def execute(self, sql: str, args: Any = None) -> None:
        self.queries.append(sql)

    async def fetchall(self) -> list[tuple[Any, ...]]:
        return list(self._rows)


class _WarmCK:
    def __init__(self, inds: dict[tuple[str, str], dict[str, Any]]) -> None:
        self._inds = inds
        self.calls = 0

    async def fetch_latest_indicators(self) -> dict[tuple[str, str], dict[str, Any]]:
        self.calls += 1
        return dict(self._inds)


def _sample_rows() -> list[StockRow]:
    return [
        StockRow(
            market="A_SHARE",
            symbol="600519",
            name="贵州茅台",
            board="白酒",
            market_board="MAIN",
            industry="白酒",
            concepts="消费,核心资产",
            is_st=False,
            pe_ttm=25.0,
            pb=7.5,
            market_cap=1.9e12,
            turnover_rate=0.6,
            volume_ratio=1.5,
            main_net_inflow=2e8,
            main_inflow_pct=5.2,
            roe=30.0,
            last=1500.0,
            open=1460.0,
            high=1520.0,
            low=1450.0,
            pre_close=1450.0,
            pct=3.45,
            volume=200_000.0,
            amount=3.0e9,
            amplitude=4.83,
            ind_close=1500.0,
            ma5=1480.0,
            ma10=1460.0,
            ma20=1440.0,
            ma60=1400.0,
            ma_bull=1,
            macd_cross=1,
            rsi14=62.0,
            vol_ratio_5d=1.8,
            is_new_high_20d=1,
            is_new_high_60d=1,
            consec_up_days=4,
            consec_down_days=0,
            score_total=85.0,
            score_fundamental=95.0,
            score_capital=80.0,
            score_news=75.0,
            score_behavior=90.0,
            score_date="2026-12-28",
        ),
        StockRow(
            market="A_SHARE",
            symbol="300750",
            name="宁德时代",
            board="电池",
            market_board="CHINEXT",
            industry="锂电",
            concepts="新能源,储能",
            is_st=False,
            pe_ttm=18.0,
            pb=4.2,
            market_cap=1.1e12,
            turnover_rate=2.1,
            volume_ratio=2.4,
            main_net_inflow=5e8,
            main_inflow_pct=8.0,
            roe=22.0,
            last=220.0,
            open=205.0,
            high=222.0,
            low=200.0,
            pre_close=200.0,
            pct=10.0,
            volume=1_500_000.0,
            amount=3.3e9,
            amplitude=11.0,
            ind_close=220.0,
            ma5=210.0,
            ma10=205.0,
            ma20=200.0,
            ma60=195.0,
            ma_bull=1,
            macd_cross=1,
            rsi14=74.0,
            vol_ratio_5d=2.6,
            is_new_high_20d=1,
            is_new_high_60d=0,
            consec_up_days=3,
            consec_down_days=0,
            score_total=82.0,
            score_fundamental=70.0,
            score_capital=96.0,
            score_news=88.0,
            score_behavior=74.0,
            score_date="2026-12-28",
        ),
        StockRow(
            market="A_SHARE",
            symbol="000999",
            name="*ST示例",
            board="医药",
            market_board="MAIN",
            industry="医药",
            concepts="中药",
            is_st=True,
            pe_ttm=80.0,
            pb=9.0,
            market_cap=5e9,
            turnover_rate=4.5,
            volume_ratio=0.9,
            main_net_inflow=-1e7,
            main_inflow_pct=-2.0,
            roe=4.0,
            last=8.5,
            open=9.1,
            high=9.2,
            low=8.4,
            pre_close=9.0,
            pct=-5.56,
            volume=50_000.0,
            amount=4.2e6,
            amplitude=8.89,
            ind_close=8.5,
            ma5=9.0,
            ma10=9.2,
            ma20=9.5,
            ma60=10.0,
            ma_bull=0,
            macd_cross=-1,
            rsi14=24.0,
            vol_ratio_5d=0.8,
            is_new_high_20d=0,
            is_new_high_60d=0,
            consec_up_days=0,
            consec_down_days=4,
            score_total=45.0,
            score_fundamental=40.0,
            score_capital=35.0,
            score_news=55.0,
            score_behavior=50.0,
            score_date="2026-12-28",
        ),
    ]


def test_snapshot_store_warm_and_hot_refresh_chunking_and_atomic_swap():
    pg_rows = [
        (
            "A_SHARE",
            f"60{i:04d}",
            f"标的{i}",
            "主板",
            "MAIN",
            "半导体",
            "算力",
            False,
            20.0,
            3.0,
            1e10,
            8e9,
            1.5,
            1.2,
            1e7,
            2.0,
            15.0,
            78.5,
            80.0,
            76.0,
            74.0,
            84.0,
            "2026-12-28",
        )
        for i in range(1005)
    ]
    pool = _WarmPool(pg_rows)
    ck = _WarmCK(
        {
            ("A_SHARE", "600000"): {
                "ind_close": 50.0,
                "ma5": 49.0,
                "ma10": 48.0,
                "ma20": 47.0,
                "ma60": 45.0,
                "ma_bull": 1,
                "macd_cross": 1,
                "rsi14": 58.0,
                "vol_ratio_5d": 2.1,
                "is_new_high_20d": 1,
                "is_new_high_60d": 0,
                "consec_up_days": 3,
                "consec_down_days": 0,
            }
        }
    )
    hashes = {
        "snap:A_SHARE:600000": {
            "last": "52.5",
            "open": "50.0",
            "high": "53.0",
            "low": "49.5",
            "pre_close": "50.0",
            "pct": "5.0",
            "vol": "123456",
            "amount": "6481440",
            "amplitude": "7.0",
            "ts": "1735000000000",
        }
    }
    rdb = _FakePipelineRedis(hashes)
    store = MarketSnapshotStore(pool=pool, ck=ck, rdb=rdb, chunk_size=500)

    counts = run(store.refresh_warm())
    assert counts == {"A_SHARE": 1005}
    assert len(pool.queries) == 1 and "LEFT JOIN symbol_score_latest" in pool.queries[0]
    assert ck.calls == 1
    before_list = store.get_market("A_SHARE")

    updated = run(store.refresh_hot())
    assert updated == 1
    # 1005 symbols chunked as 500 + 500 + 5.
    assert rdb.chunk_sizes == [500, 500, 5]
    after_list = store.get_market("A_SHARE")
    # Atomic swap replaces the list reference rather than mutating in place.
    assert after_list is not before_list
    row = store.get_row("A_SHARE", "600000")
    assert row is not None
    assert row.last == 52.5 and row.volume == 123456.0 and row.pct == 5.0
    assert row.ma_bull == 1 and row.score_total == 78.5 and row.score_fundamental == 80.0


def test_in_memory_screener_all_20_conditions_and_lazy_hit_reason():
    class CountingFormatter(HitReasonFormatter):
        def __init__(self) -> None:
            super().__init__()
            self.calls = 0

        def format(self, cond, row):
            self.calls += 1
            return super().format(cond, row)

    store = MarketSnapshotStore()
    store.replace_market("A_SHARE", _sample_rows())
    fmt = CountingFormatter()
    screener = InMemoryScreener(store, formatter=fmt)

    # hit_reason must ONLY be formatted for final [:limit] slice (limit=1 out of 3 matches).
    top1 = screener.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 1.0}), limit=1)
    assert len(top1) == 1 and fmt.calls == 1 and top1[0]["hit_reason"]

    cases = [
        ({"type": "PRICE_ABOVE", "threshold": 500}, ["600519"]),
        ({"type": "PRICE_BELOW", "threshold": 20}, ["000999"]),
        ({"type": "PRICE_RANGE", "low": 100, "high": 300}, ["300750"]),
        ({"type": "PCT_CHANGE", "threshold": 5, "direction": "up"}, ["300750"]),
        ({"type": "PCT_CHANGE", "threshold": 5, "direction": "down"}, ["000999"]),
        ({"type": "PCT_CHANGE", "threshold": 5}, ["300750", "000999"]),
        ({"type": "VOLUME_ABOVE", "threshold": 1_000_000}, ["300750"]),
        ({"type": "VOLUME_BELOW", "threshold": 100_000}, ["000999"]),
        ({"type": "PCT_RANGE", "low_pct": 1.0, "high_pct": 5.0}, ["600519"]),
        ({"type": "AMOUNT_ABOVE", "threshold": 3.1e9}, ["300750"]),
        ({"type": "MA_BULL"}, ["300750", "600519"]),
        ({"type": "MACD_GOLDEN"}, ["300750", "600519"]),
        ({"type": "MACD_DEATH"}, ["000999"]),
        ({"type": "RSI_BELOW", "threshold": 30}, ["000999"]),
        ({"type": "RSI_ABOVE", "threshold": 70}, ["300750"]),
        ({"type": "NEW_HIGH", "period": 60}, ["600519"]),
        ({"type": "NEW_HIGH", "period": 20}, ["300750", "600519"]),
        ({"type": "CONSEC_UP", "days": 4}, ["600519"]),
        ({"type": "CONSEC_DOWN", "days": 3}, ["000999"]),
        ({"type": "ABOVE_MA", "period": 20}, ["300750", "600519"]),
        ({"type": "VOL_RATIO_ABOVE", "threshold": 2.0}, ["300750"]),
        ({"type": "AMPLITUDE_ABOVE", "threshold": 10.0}, ["300750"]),
        ({"type": "LIMIT_UP"}, ["300750"]),
        (
            {"any": [{"type": "LIMIT_UP"}, {"type": "CONSEC_DOWN", "days": 4}]},
            ["300750", "000999"],
        ),
    ]
    for raw_cond, expected in cases:
        got = [r["symbol"] for r in screener.screen(parse_condition(raw_cond), sort_by="pct_desc")]
        assert got == expected, f"condition {raw_cond} -> got {got}, expected {expected}"


def test_in_memory_screener_score_filters_sorts_and_custom_weights():
    store = MarketSnapshotStore()
    store.replace_market("A_SHARE", _sample_rows())
    screener = InMemoryScreener(store)
    any_price = parse_condition({"type": "PRICE_ABOVE", "threshold": 0.01})

    # 5 score sorts
    assert [r["symbol"] for r in screener.screen(any_price, sort_by="score_total_desc")] == [
        "600519",
        "300750",
        "000999",
    ]
    assert [r["symbol"] for r in screener.screen(any_price, sort_by="score_fundamental_desc")][0] == "600519"
    assert [r["symbol"] for r in screener.screen(any_price, sort_by="score_capital_desc")][0] == "300750"
    assert [r["symbol"] for r in screener.screen(any_price, sort_by="score_news_desc")][0] == "300750"
    assert [r["symbol"] for r in screener.screen(any_price, sort_by="score_behavior_desc")][0] == "600519"

    # Custom weights heavy on capital + news flip 300750 ahead of 600519!
    cap_heavy = ScoreWeights(fundamental=0, capital=80, news=20, behavior=0)
    reweighted = screener.screen(any_price, sort_by="score_total_desc", score_weights=cap_heavy)
    assert reweighted[0]["symbol"] == "300750"
    assert reweighted[0]["score_total"] == 94.4  # (96*80 + 88*20)/100
    assert reweighted[1]["symbol"] == "600519"
    assert reweighted[1]["score_total"] == 79.0  # (80*80 + 75*20)/100

    # Custom weights also drive score_total_min filtering.
    filtered_w = screener.screen(
        any_price,
        filters=ScreenFilters(score_total_min=90.0),
        score_weights=cap_heavy,
    )
    assert [r["symbol"] for r in filtered_w] == ["300750"]

    # Individual dimension score filters
    assert [
        r["symbol"]
        for r in screener.screen(
            any_price,
            filters=ScreenFilters(
                exclude_st=True,
                score_fundamental_min=90.0,
                score_capital_min=75.0,
                score_news_min=70.0,
                score_behavior_min=85.0,
            ),
        )
    ] == ["600519"]


def test_service_uses_snapshot_when_warm_and_falls_back_to_ck_when_cold():
    ck = FakeCK([{"symbol": "000001", "last": 12.0, "pct": 1.0, "volume": 100}])
    cold_store = MarketSnapshotStore()
    svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), snapshot_store=cold_store)

    # Cold store -> seamless fallback to ClickHouseReader.
    res_cold = run(svc.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 1.0})))
    assert ck.calls == 1 and res_cold["symbols"][0]["symbol"] == "000001"

    # Populate store -> runs in-memory without calling ClickHouseReader.
    cold_store.replace_market("A_SHARE", _sample_rows())
    res_warm = run(
        svc.screen(
            parse_condition({"type": "LIMIT_UP"}),
            filters=ScreenFilters(exclude_st=True),
            sort_by="score_capital_desc",
        )
    )
    assert ck.calls == 1
    assert [r["symbol"] for r in res_warm["symbols"]] == ["300750"]
