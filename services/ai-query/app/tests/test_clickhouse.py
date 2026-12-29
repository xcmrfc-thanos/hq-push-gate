"""Unit tests for ClickHouse SQL compilers, HitReasonFormatter, and async ClickHouseReader."""
from __future__ import annotations

import itertools

import httpx
import pytest

from app.domain.condition import parse_condition
from app.domain.hit_reason import format_hit_reason
from app.infrastructure.ck_compiler import (
    SNAPSHOT_TABLE,
    SORT_WHITELIST,
    ClickHouseSQLCompiler,
)
from app.infrastructure.clickhouse import ClickHouseReader
from app.tests.conftest import run


def _parse_multipart_field_names(raw: bytes, boundary: str) -> dict[str, str]:
    fields: dict[str, str] = {}
    marker = b"--" + boundary.encode()
    for part in raw.split(marker)[1:]:
        if part.startswith(b"--"):
            break
        part = part.lstrip(b"\r\n")
        head, sep, body = part.partition(b"\r\n\r\n")
        assert sep
        name = None
        for line in head.decode("utf-8").split("\r\n"):
            if line.lower().startswith("content-disposition:"):
                for token in line.split(";"):
                    token = token.strip()
                    if token.startswith("name="):
                        name = token[5:].strip('"')
        assert name is not None
        fields[name] = body.rstrip(b"\r\n").decode("utf-8")
    return fields


def test_compiler_direction_groups_and_unique_params():
    compiler = ClickHouseSQLCompiler(lookback_days=7)
    params: dict[str, str] = {}
    up = compiler.compile_node(
        parse_condition('{"type":"PCT_CHANGE","threshold":5,"direction":"up"}'),
        params,
        itertools.count(),
    )
    assert ">= {p0:Float64}" in up and "abs(" not in up

    params = {}
    down = compiler.compile_node(
        parse_condition('{"type":"PCT_CHANGE","threshold":-5}'), params, itertools.count()
    )
    assert "<= -{p0:Float64}" in down

    params = {}
    grp = compiler.compile_node(
        parse_condition('{"all":[{"type":"PRICE_ABOVE","threshold":10},{"type":"PRICE_BELOW","threshold":50}]}'),
        params,
        itertools.count(),
    )
    assert grp.startswith("(") and grp.endswith(")") and " AND " in grp
    assert sorted(params) == ["p0", "p1"]


def test_compiler_injection_resistance_via_symbols_and_group():
    compiler = ClickHouseSQLCompiler(lookback_days=7)
    cond = parse_condition(
        {
            "all": [
                {"type": "ABOVE_MA", "period": 20},
                {"type": "VOL_RATIO_ABOVE", "threshold": 3},
                {"type": "AMPLITUDE_ABOVE", "threshold": 4},
            ]
        }
    )
    sql, qparams = compiler.compile_query(
        cond,
        sort_by="amplitude_desc",
        allowed_symbols=["600519", "000001'; DROP TABLE tick_local --"],
        now_ms=1_700_000_000_000,
    )
    assert f"FROM {SNAPSHOT_TABLE}" in sql
    assert "DROP TABLE" not in sql and "DROP TABLE" not in str(qparams)
    assert qparams["syms"] == "['600519']"
    assert "3.0" not in sql and "4.0" not in sql
    assert qparams["p0"] == "3.0" and qparams["p1"] == "4.0"


def test_compiler_new_indicator_conditions_and_exposed_fields():
    compiler = ClickHouseSQLCompiler(lookback_days=7)

    sql, params = compiler.compile_query(parse_condition({"type": "ABOVE_MA", "period": 20}))
    assert "ma20 > 0 AND close >= ma20" in sql
    for alias in ("rsi14", "vol_ratio_5d", "consec_up_days", "consec_down_days", "ma5", "ma20", "ma60", "amplitude"):
        assert f"AS {alias}" in sql

    sql, params = compiler.compile_query(parse_condition({"type": "VOL_RATIO_ABOVE", "threshold": 2.5}))
    assert "vol_ratio_5d >= {p0:Float64}" in sql and params["p0"] == "2.5"

    sql, params = compiler.compile_query(parse_condition({"type": "CONSEC_DOWN", "days": 4}))
    assert "consec_down_days >= {p0:UInt16}" in sql and params["p0"] == "4"

    sql, _ = compiler.compile_query(parse_condition({"type": "MACD_DEATH"}))
    assert "ind_macd_cross = -1" in sql

    sql, params = compiler.compile_query(parse_condition({"type": "LIMIT_UP"}))
    assert "pre_close > 0 AND pct >= {p0:Float64}" in sql
    assert params["p0"] == "9.8" and "9.8" not in sql


def test_compiler_snapshot_and_indicator_joins():
    compiler = ClickHouseSQLCompiler(lookback_days=7)
    sql, params = compiler.compile_query(
        parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 6.5}),
        sort_by="amplitude_desc",
        now_ms=1_700_000_000_000,
    )
    assert "stock_daily_indicator" not in sql
    assert "HAVING amplitude >= {p0:Float64}" in sql
    assert "ORDER BY amplitude DESC, last_price DESC" in sql
    assert params["p0"] == "6.5" and "6.5" not in sql

    ind_sql, ind_params = compiler.compile_query(
        parse_condition({"type": "MA_BULL"}),
        sort_by="vol_ratio_desc",
        allowed_symbols=["600519"],
    )
    assert "LEFT JOIN (" in ind_sql and "stock_daily_indicator" in ind_sql
    assert ind_params["ind_days"] == "30"
    assert "date >= today() - {ind_days:UInt16}" in ind_sql
    # Tuple argMax collapses duplicate argMax calls; symbol IN {syms} pushed into subquery i;
    # duplicate ind_rsi14/ind_consec_up wire aliases dropped.
    assert "WITH argMax(" in ind_sql
    assert ind_sql.count("symbol IN {syms:Array(String)}") == 2
    assert "AS ind_rsi14" not in ind_sql and "AS ind_consec_up" not in ind_sql
    assert {"amplitude_desc", "vol_ratio_desc", "rsi_asc"} <= set(SORT_WHITELIST)

    # Indicator-only sort forces join even for price condition
    join_for_sort, _ = compiler.compile_query(
        parse_condition({"type": "PRICE_ABOVE", "threshold": 10}), sort_by="rsi_asc"
    )
    assert "stock_daily_indicator" in join_for_sort

    with pytest.raises(ValueError):
        compiler.compile_query(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}), sort_by="bad")
    with pytest.raises(ValueError):
        compiler.compile_query(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}), market="INVALID")


def test_reader_reads_env_credentials_and_ignores_legacy_table_knob(monkeypatch):
    monkeypatch.setenv("HQ_CLICKHOUSE_USER", "env-user")
    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "env-pass")
    monkeypatch.setenv("HQ_AI_SCREEN_SNAPSHOT_TABLE", "tick_local")
    reader = ClickHouseReader()
    assert reader.user == "env-user" and reader.password == "env-pass"
    sql, _ = reader.build_sql(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
    assert "FROM stock_snapshot_latest" in sql and "tick_local" not in sql
    run(reader.aclose())


def test_hit_reason_formatter():
    g = parse_condition(
        '{"all":[{"type":"PRICE_ABOVE","threshold":10},{"type":"PRICE_BELOW","threshold":50}]}'
    )
    reason = format_hit_reason(g, {"last": 20, "volume": 1})
    assert " AND " in reason and "last 20 > 10.0" in reason
    assert (
        format_hit_reason(parse_condition({"type": "PCT_CHANGE", "threshold": 3}), {"last": 10})
        == "abs(pct) >= 3.0%"
    )
    assert (
        format_hit_reason(parse_condition({"type": "PCT_CHANGE", "threshold": 3, "direction": "up"}), {"last": 10})
        == "pct >= 3.0%"
    )
    assert (
        format_hit_reason(parse_condition({"type": "PCT_CHANGE", "threshold": 3, "direction": "down"}), {"last": 10})
        == "pct <= -3.0%"
    )
    assert format_hit_reason(parse_condition({"type": "MA_BULL"}), {}) == "均线多头排列"


def test_async_reader_screen_posts_multipart_with_basic_auth():
    captured: dict = {}

    async def handler(request: httpx.Request) -> httpx.Response:
        captured["method"] = request.method
        captured["url"] = str(request.url)
        captured["content_type"] = request.headers.get("content-type", "")
        captured["auth"] = request.headers.get("authorization", "")
        boundary = captured["content_type"].split("boundary=", 1)[1].strip('"')
        captured["form"] = _parse_multipart_field_names(request.content, boundary)
        return httpx.Response(
            200,
            json={
                "data": [
                    {
                        "symbol": "600519",
                        "last_price": "1330.0",
                        "pre_close": "1300.0",
                        "volume": "100000",
                        "amount": "1.33e8",
                        "amplitude": "4.5",
                        "rsi14": "68.2",
                        "vol_ratio_5d": "2.1",
                        "consec_up_days": "3",
                        "consec_down_days": "0",
                        "ma5": "1320.5",
                        "ma20": "1290.0",
                        "ma60": "1250.0",
                    }
                ]
            },
        )

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        reader = ClickHouseReader(base_url="http://ck.test:8123", user="u", password="p", http_client=client)
        rows = await reader.screen(
            parse_condition({"type": "MA_BULL"}),
            allowed_symbols=[f"{i:06d}" for i in range(6000)],
        )
        await client.aclose()
        assert captured["method"] == "POST"
        assert "max_execution_time=7" in captured["url"]
        assert "max_memory_usage=" in captured["url"]
        assert captured["content_type"].startswith("multipart/form-data")
        assert captured["auth"].startswith("Basic ")
        assert "FROM stock_snapshot_latest" in captured["form"]["query"]
        assert "param_mkt" in captured["form"]
        assert captured["form"]["param_syms"].startswith("['000000','000001'")
        row = rows[0]
        assert row["symbol"] == "600519" and row["pct"] == 2.31
        assert row["amplitude"] == 4.5 and row["rsi14"] == 68.2 and row["vol_ratio_5d"] == 2.1
        assert row["consec_up_days"] == 3 and row["ma5"] == 1320.5 and row["ma60"] == 1250.0
        assert row["hit_reason"] == "均线多头排列"

    run(case())


def test_async_preview_frequency_notes_and_empty_inputs():
    captured: dict = {}

    async def handler(request: httpx.Request) -> httpx.Response:
        captured["body"] = request.content.decode("utf-8")
        return httpx.Response(
            200,
            json={
                "data": [
                    {"date": "2026-06-03", "hits": "7"},
                    {"date": "2026-06-01", "hits": "3"},
                    {"date": "2026-06-02", "hits": "5"},
                ]
            },
        )

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        reader = ClickHouseReader(base_url="http://ck.test:8123", user="u", password="p", http_client=client)

        nested = parse_condition({"all": [{"type": "MA_BULL"}, {"type": "AMPLITUDE_ABOVE", "threshold": 5.0}]})
        result = await reader.preview_frequency(nested, days=5, allowed_symbols=["600519"])
        assert result["recent"] == [
            {"date": "2026-06-01", "hits": 3},
            {"date": "2026-06-02", "hits": 5},
            {"date": "2026-06-03", "hits": 7},
        ]
        assert result["avg_daily"] == 5.0 and result["max_daily"] == 7 and result["min_daily"] == 3
        assert "note" in result and "AMPLITUDE_ABOVE" in result["note"]
        assert "stock_daily_indicator" in captured["body"]

        ind = await reader.preview_frequency(parse_condition({"type": "ABOVE_MA", "period": 20}), days=3)
        assert "note" not in ind
        # FrequencySQLCompiler projects only columns referenced by cond (close + ma20, not rsi14/macd_cross).
        assert "ma20" in captured["body"] and "close" in captured["body"]
        assert "rsi14" not in captured["body"] and "macd_cross" not in captured["body"]

        empty = await reader.preview_frequency(
            parse_condition({"type": "PRICE_ABOVE", "threshold": 10}), days=30, allowed_symbols=[]
        )
        assert empty["recent"] == [] and empty["avg_daily"] == 0.0 and "note" in empty

        with pytest.raises(ValueError):
            await reader.preview_frequency(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}), market="INVALID")
        await client.aclose()

    run(case())


def test_frequency_preview_caches_in_redis_15min_ttl():
    calls = 0

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        return httpx.Response(200, json={"data": [{"date": "2026-06-01", "hits": "9"}]})

    async def case() -> None:
        from app.tests.conftest import FakeRedis

        rdb = FakeRedis()
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        reader = ClickHouseReader(
            base_url="http://ck.test:8123", user="u", password="p", http_client=client, rdb=rdb
        )
        cond = parse_condition({"type": "MA_BULL"})
        first = await reader.preview_frequency(cond, days=10)
        second = await reader.preview_frequency(cond, days=10)
        await client.aclose()
        assert first == second and calls == 1
        assert len(rdb.set_calls) == 1 and rdb.set_calls[0][2] == 900

    run(case())
