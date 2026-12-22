"""P1-02 回归测试：AIQuery 条件 14→20 类、全指标透出、新排序与 30 天频次预览。"""
from __future__ import annotations

import itertools
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

import httpx
import pytest

from app.domain.condition import (
    AboveMa, AmplitudeAbove, ConsecDown, LimitUp, MacdDeath, VolRatioAbove,
    _LEAF_MODELS, has_indicator_condition, parse_condition, to_json,
)
from app.infrastructure.clickhouse import SORT_WHITELIST, ClickHouseReader, _cond_fragment
from app.infrastructure.symbol_repo import sort_rows_by_fundamental


def _reader_with_handler(handler) -> ClickHouseReader:
    reader = ClickHouseReader(base_url="http://ck.test:8123", user="u", password="p", lookback_days=7)
    reader._http.close()
    reader._http = httpx.Client(transport=httpx.MockTransport(handler))
    return reader


# ---- 条件白名单 14 → 20 ----

def test_six_new_conditions_parse_and_defaults():
    assert isinstance(parse_condition({"type": "ABOVE_MA"}), AboveMa)
    assert parse_condition({"type": "ABOVE_MA"}).period == 20
    assert parse_condition({"type": "ABOVE_MA", "period": "60"}).period == 60

    v = parse_condition({"type": "VOL_RATIO_ABOVE", "threshold": 2.5})
    assert isinstance(v, VolRatioAbove) and v.threshold == 2.5
    a = parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 5.0})
    assert isinstance(a, AmplitudeAbove) and a.threshold == 5.0
    d = parse_condition({"type": "CONSEC_DOWN", "days": 3})
    assert isinstance(d, ConsecDown) and d.days == 3
    assert isinstance(parse_condition({"type": "MACD_DEATH"}), MacdDeath)

    lu = parse_condition({"type": "LIMIT_UP"})
    assert isinstance(lu, LimitUp) and lu.threshold == 9.8
    assert parse_condition({"type": "LIMIT_UP", "threshold": 19.8}).threshold == 19.8
    assert '"threshold":9.8' in to_json(lu).replace(" ", "")


def test_new_conditions_validation_bounds_and_whitelist_count():
    assert len(_LEAF_MODELS) == 20
    bad_cases = [
        {"type": "ABOVE_MA", "period": 30},
        {"type": "ABOVE_MA", "period": "abc"},
        {"type": "VOL_RATIO_ABOVE", "threshold": 0},
        {"type": "VOL_RATIO_ABOVE", "threshold": 101},
        {"type": "AMPLITUDE_ABOVE", "threshold": -1},
        {"type": "AMPLITUDE_ABOVE", "threshold": 100.1},
        {"type": "CONSEC_DOWN", "days": 1},
        {"type": "CONSEC_DOWN", "days": 21},
        {"type": "LIMIT_UP", "threshold": 0},
        {"type": "LIMIT_UP", "threshold": 101},
    ]
    for raw in bad_cases:
        with pytest.raises(ValueError):
            parse_condition(raw)


def test_has_indicator_condition_flags_new_daily_types():
    for ctype in ("ABOVE_MA", "VOL_RATIO_ABOVE", "CONSEC_DOWN", "MACD_DEATH"):
        assert has_indicator_condition(parse_condition({"type": ctype, **(
            {"threshold": 2} if ctype == "VOL_RATIO_ABOVE" else
            {"days": 3} if ctype == "CONSEC_DOWN" else {})})) is True
    # 实时快照即可满足的条件不强制联查日频表
    assert has_indicator_condition(parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 4})) is False
    assert has_indicator_condition(parse_condition({"type": "LIMIT_UP"})) is False


# ---- build_sql：新条件片段 / 指标透出 / 新排序 / 参数化 ----

def test_build_sql_amplitude_condition_on_snapshot_without_join():
    reader = ClickHouseReader(base_url="http://127.0.0.1:23004", lookback_days=7)
    sql, params = reader.build_sql(
        parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 6.5}),
        market="A_SHARE", sort_by="amplitude_desc", now_ms=1_700_000_000_000,
    )
    assert "stock_daily_indicator" not in sql
    assert "argMax(amplitude, (ts_ms, ingest_version))  AS amplitude" in sql
    assert "HAVING amplitude >= {p0:Float64}" in sql
    assert "ORDER BY amplitude DESC, last_price DESC" in sql
    assert params["p0"] == "6.5"
    assert "6.5" not in sql
    reader.close()


def test_build_sql_new_indicator_conditions_and_exposed_fields():
    reader = ClickHouseReader(base_url="http://127.0.0.1:23004", lookback_days=7)

    sql, params = reader.build_sql(parse_condition({"type": "ABOVE_MA", "period": 20}))
    assert "ma20 > 0 AND close >= ma20" in sql
    assert "coalesce(i.ma20, 0.0) AS ma20" in sql
    assert "coalesce(i.ma5, 0.0) AS ma5" in sql
    assert "coalesce(i.ma60, 0.0) AS ma60" in sql

    sql, params = reader.build_sql(parse_condition({"type": "VOL_RATIO_ABOVE", "threshold": 2.5}))
    assert "vol_ratio_5d >= {p0:Float64}" in sql and params["p0"] == "2.5"
    assert "coalesce(i.vol_ratio_5d, 0.0) AS vol_ratio_5d" in sql

    sql, params = reader.build_sql(parse_condition({"type": "CONSEC_DOWN", "days": 4}))
    assert "consec_down_days >= {p0:UInt16}" in sql and params["p0"] == "4"
    assert "coalesce(i.consec_down_days, 0) AS consec_down_days" in sql

    sql, params = reader.build_sql(parse_condition({"type": "MACD_DEATH"}))
    assert "ind_macd_cross = -1" in sql
    assert "coalesce(i.ind_macd_cross, 0) AS ind_macd_cross" in sql

    sql, params = reader.build_sql(parse_condition({"type": "LIMIT_UP"}))
    assert "pre_close > 0 AND pct >= {p0:Float64}" in sql
    assert params["p0"] == "9.8" and "9.8" not in sql

    # 所有日频指标字段均透出（含 amplitude）
    indicator_sql, _ = reader.build_sql(parse_condition({"type": "ABOVE_MA", "period": 20}))
    for alias in ("rsi14", "vol_ratio_5d", "consec_up_days", "consec_down_days",
                  "ma5", "ma20", "ma60", "amplitude"):
        assert f"AS {alias}" in indicator_sql
    reader.close()


def test_sort_whitelist_new_entries_and_indicator_columns():
    assert {"amplitude_desc", "vol_ratio_desc", "rsi_asc"} <= set(SORT_WHITELIST)
    reader = ClickHouseReader(base_url="http://127.0.0.1:23004")
    sql, _ = reader.build_sql(parse_condition({"type": "RSI_BELOW", "threshold": 30}),
                              sort_by="vol_ratio_desc")
    assert "ORDER BY vol_ratio_5d DESC, last_price DESC" in sql
    sql, _ = reader.build_sql(parse_condition({"type": "RSI_ABOVE", "threshold": 70}),
                              sort_by="rsi_asc")
    assert "ORDER BY rsi14 ASC, last_price DESC" in sql
    # 仅含指标列的排序会自动联查日频表，保证排序别名可解析
    sql, _ = reader.build_sql(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}),
                              sort_by="vol_ratio_desc")
    assert "stock_daily_indicator" in sql
    with pytest.raises(ValueError):
        reader.build_sql(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}),
                         sort_by="evil DESC; DROP TABLE x")
    reader.close()


def test_sql_injection_cannot_enter_sql_via_symbols_or_group():
    reader = ClickHouseReader(base_url="http://127.0.0.1:23004")
    cond = parse_condition({
        "all": [
            {"type": "ABOVE_MA", "period": 20},
            {"type": "VOL_RATIO_ABOVE", "threshold": 3},
            {"type": "AMPLITUDE_ABOVE", "threshold": 4},
        ]
    })
    sql, params = reader.build_sql(
        cond, sort_by="amplitude_desc",
        allowed_symbols=["600519", "000001'; DROP TABLE tick_local --"],
    )
    assert "DROP TABLE" not in sql
    assert "DROP TABLE" not in str(params)
    assert params["syms"] == "['600519']"
    assert "3.0" not in sql and "4.0" not in sql
    assert params["p0"] == "3.0" and params["p1"] == "4.0"
    # 组合片段只含固定白名单表达式
    fragment = _cond_fragment(cond, {}, itertools.count())
    assert "ma20 > 0 AND close >= ma20" in fragment and " OR " not in fragment
    reader.close()


def test_screen_exposes_amplitude_and_indicator_fields():
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"data": [{
            "symbol": "600519", "last_price": "1330.0", "pre_close": "1300.0",
            "volume": "100000", "amount": "1.33e8", "amplitude": "4.5",
            "rsi14": "68.2", "vol_ratio_5d": "2.1", "consec_up_days": "3",
            "consec_down_days": "0", "ma5": "1320.5", "ma20": "1290.0", "ma60": "1250.0",
        }]})

    reader = _reader_with_handler(handler)
    rows = reader.screen(parse_condition({"type": "MA_BULL"}))
    assert len(rows) == 1
    row = rows[0]
    assert row["amplitude"] == 4.5
    assert row["rsi14"] == 68.2 and row["vol_ratio_5d"] == 2.1
    assert row["consec_up_days"] == 3 and row["consec_down_days"] == 0
    assert row["ma5"] == 1320.5 and row["ma20"] == 1290.0 and row["ma60"] == 1250.0
    assert row["hit_reason"] == "均线多头排列"
    reader.close()


# ---- preview_frequency：30 天频次预览 ----

def test_preview_frequency_aggregates_recent_days_and_has_note_for_realtime():
    captured: dict = {}

    def handler(request: httpx.Request) -> httpx.Response:
        content = request.content.decode("utf-8")
        captured["body"] = content
        return httpx.Response(200, json={"data": [
            {"date": "2026-06-03", "hits": "7"},
            {"date": "2026-06-01", "hits": "3"},
            {"date": "2026-06-02", "hits": "5"},
        ]})

    reader = _reader_with_handler(handler)
    result = reader.preview_frequency(
        parse_condition({"type": "PCT_CHANGE", "threshold": 3, "direction": "up"}),
        market="A_SHARE", days=5, allowed_symbols=["600519", "000001"],
    )
    assert result["days"] == 5
    assert result["recent"] == [
        {"date": "2026-06-01", "hits": 3},
        {"date": "2026-06-02", "hits": 5},
        {"date": "2026-06-03", "hits": 7},
    ]
    assert result["avg_daily"] == 5.0
    assert result["max_daily"] == 7 and result["min_daily"] == 3
    assert "note" in result and "实时" in result["note"]
    assert "stock_daily_indicator" in captured["body"]
    assert "param_mkt" in captured["body"] and "A_SHARE" in captured["body"]
    # 数值仅走参数位，不进入 SQL 文本
    assert "pct_chg >= {p0:Float64}" in captured["body"]
    reader.close()


def test_preview_frequency_indicator_condition_has_no_realtime_note():
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"data": [
            {"date": "2026-06-01", "hits": 2},
        ]})

    reader = _reader_with_handler(handler)
    result = reader.preview_frequency(parse_condition({"type": "ABOVE_MA", "period": 20}), days=3)
    assert result["days"] == 3
    assert result["recent"] == [{"date": "2026-06-01", "hits": 2}]
    assert "note" not in result
    assert result["avg_daily"] == 2.0 and result["max_daily"] == 2 and result["min_daily"] == 2


def test_preview_frequency_empty_and_invalid_inputs():
    reader = ClickHouseReader(base_url="http://127.0.0.1:23004")
    out = reader.preview_frequency(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}),
                                   days=30, allowed_symbols=[])
    assert out["recent"] == [] and out["avg_daily"] == 0.0 and out["days"] == 30
    assert "note" in out
    with pytest.raises(ValueError):
        reader.preview_frequency(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}),
                                 market="INVALID")
    reader.close()


# ---- sort_rows_by_fundamental：基本面 7 排序 + 缺失沉底 ----

def test_sort_rows_by_fundamental_all_sorts_and_missing_sink():
    rows = [
        {"symbol": "A", "pe_ttm": 30.0, "market_cap": 5e10, "turnover_rate": 2.0,
         "main_net_inflow": 1e8, "roe": 12.0},
        {"symbol": "B", "pe_ttm": None, "market_cap": None, "turnover_rate": None,
         "main_net_inflow": None, "roe": None},
        {"symbol": "C", "pe_ttm": 10.0, "market_cap": 1e11, "turnover_rate": 8.0,
         "main_net_inflow": 5e8, "roe": 20.0},
        {"symbol": "D", "pe_ttm": 20.0, "market_cap": 2e10, "turnover_rate": 5.0,
         "main_net_inflow": -2e7, "roe": 8.0},
    ]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "pe_asc")] == ["C", "D", "A", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "pe_desc")] == ["A", "D", "C", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "market_cap_desc")] == ["C", "A", "D", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "market_cap_asc")] == ["D", "A", "C", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "turnover_desc")] == ["C", "D", "A", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "main_inflow_desc")] == ["C", "A", "D", "B"]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "roe_desc")] == ["C", "A", "D", "B"]
    # 稳定且不修改入参
    assert [r["symbol"] for r in rows] == ["A", "B", "C", "D"]
    with pytest.raises(ValueError):
        sort_rows_by_fundamental(rows, "evil_desc")


def test_sort_rows_by_fundamental_non_numeric_and_missing_keys_sink():
    rows = [
        {"symbol": "X"},
        {"symbol": "Y", "roe": "N/A"},
        {"symbol": "Z", "roe": 15.5},
        {"symbol": "W", "roe": 3.0},
    ]
    assert [r["symbol"] for r in sort_rows_by_fundamental(rows, "roe_desc")] == ["Z", "W", "X", "Y"]
