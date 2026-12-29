"""Tests for deterministic announcement sync and 4-dimension daily objective scoring."""
from __future__ import annotations

import datetime as dt
import importlib.util
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

DISCLAIMER = "以上统计与评分仅基于公开历史与行情数据客观计算，供自行参考，不构成任何投资建议。"
FORBIDDEN_WORDS = ("推荐", "买入", "卖出", "必涨", "金股")


def _load(name: str, rel: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / rel)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def test_announcement_classifier_and_aggregation():
    mod = _load("sync_announcements", "scripts/daily/sync_announcements.py")
    assert mod.classify_title("关于2026年度业绩预增的公告") == "positive"
    assert mod.classify_title("关于股份回购方案实施进展") == "positive"
    assert mod.classify_title("股东增持公司股份公告") == "positive"
    assert mod.classify_title("2026年中期分红派息实施公告") == "positive"
    assert mod.classify_title("股东减持股份计划公告") == "negative"
    assert mod.classify_title("关于收到交易所问询函的公告") == "negative"
    assert mod.classify_title("关于收到证监会立案告知书") == "negative"
    assert mod.classify_title("关于收到监管警示函的公告") == "negative"
    assert mod.classify_title("关于公司股票退市及ST风险提示") == "negative"
    assert mod.classify_title("关于终止回购并提示风险提示") == "negative"
    assert mod.classify_title("关于召开股东大会的通知") == "neutral"

    items = [
        {
            "notice_date": "2026-12-28 00:00:00",
            "title_ch": "关于2026年度业绩预增的公告",
            "codes": [{"stock_code": "600519"}],
        },
        {
            "notice_date": "2026-12-28 00:00:00",
            "title_ch": "关于股东减持计划公告",
            "codes": [{"stock_code": "600519"}],
        },
        {
            "notice_date": "2026-12-28 00:00:00",
            "title_ch": "关于召开临时股东大会的通知",
            "codes": [{"stock_code": "600519"}],
        },
        {
            "notice_date": "2026-12-28 00:00:00",
            "title_ch": "关于2026年度业绩预增的公告",
            "codes": [{"stock_code": "600519"}],
        },
        {
            "notice_date": "2026-12-01 00:00:00",
            "title_ch": "过期公告",
            "codes": [{"stock_code": "600519"}],
        },
    ]
    rows = mod.aggregate_announcements(
        items,
        market="A_SHARE",
        since_date="2026-12-22",
        until_date="2026-12-29",
    )
    assert len(rows) == 1
    market, symbol, trade_date, total, pos, neg, neu, hl_raw = rows[0]
    assert (market, symbol, trade_date, total, pos, neg, neu) == (
        "A_SHARE",
        "600519",
        "2026-12-28",
        3,
        1,
        1,
        1,
    )
    highlights = json.loads(hl_raw)
    assert {h["category"] for h in highlights} == {"positive", "negative", "neutral"}
    assert all(set(h.keys()) == {"date", "title", "category"} for h in highlights)
    for word in FORBIDDEN_WORDS:
        assert word not in hl_raw


def test_sync_announcements_dry_run(capsys, monkeypatch):
    mod = _load("sync_announcements", "scripts/daily/sync_announcements.py")
    today = dt.datetime.now(mod.SHANGHAI_TZ).date().isoformat()
    monkeypatch.setattr(
        mod,
        "fetch_announcement_page",
        lambda **kw: {
            "data": {
                "total_hits": 1,
                "list": [
                    {
                        "notice_date": f"{today} 00:00:00",
                        "title_ch": "关于回购公司股份的公告",
                        "codes": [{"stock_code": "000001"}],
                    }
                ],
            }
        },
    )

    def _forbid_pg(**kw):
        raise AssertionError("pg_connect should not be called in --dry-run")

    monkeypatch.setattr(mod, "pg_connect", _forbid_pg)
    assert mod.main(["--dry-run", "--days", "3", "--symbols", "000001"]) == 0
    summary = json.loads(capsys.readouterr().out)
    assert summary["dry_run"] is True
    assert summary["rows_upserted"] == 0
    assert summary["rows_prepared"] == 1


def test_winsorize_and_percentile_ranks():
    mod = _load("compute_daily_scores", "scripts/daily/compute_daily_scores.py")
    vals = [float(i) for i in range(1, 100)] + [10_000.0]
    clipped = mod.winsorize(vals, 0.01, 0.99)
    assert clipped[-1] < 10_000.0
    assert clipped[0] > 1.0

    assert mod.percentile_ranks({}) == {}
    assert mod.percentile_ranks({"600519": 12.0}) == {"600519": 50.0}
    assert mod.percentile_ranks({"a": 5.0, "b": 5.0}) == {"a": 50.0, "b": 50.0}

    asc = mod.percentile_ranks({"low": 1.0, "mid": 2.0, "high": 3.0}, higher_is_better=True)
    assert asc == {"low": 0.0, "mid": 50.0, "high": 100.0}

    desc = mod.percentile_ranks({"low": 1.0, "mid": 2.0, "high": 3.0}, higher_is_better=False)
    assert desc == {"low": 100.0, "mid": 50.0, "high": 0.0}

    ties = mod.percentile_ranks({"a": 1.0, "b": 1.0, "c": 3.0}, higher_is_better=True)
    assert ties == {"a": 25.0, "b": 25.0, "c": 100.0}


def test_score_records_neutral_behavior_tag_and_disclaimer():
    mod = _load("compute_daily_scores", "scripts/daily/compute_daily_scores.py")
    meta = {
        "600519": {
            "industry": "白酒", "is_st": False, "roe": 25.0, "pe_ttm": 20.0,
            "pb": 6.0, "market_cap": 2e12, "turnover_rate": 0.8, "volume_ratio": 1.1,
        },
        "000001": {
            "industry": "银行", "is_st": False, "roe": 12.0, "pe_ttm": 6.0,
            "pb": 0.7, "market_cap": 2e11, "turnover_rate": 1.2, "volume_ratio": 1.5,
        },
        "000002": {
            "industry": "地产", "is_st": True, "roe": -5.0, "pe_ttm": -10.0,
            "pb": 0.5, "market_cap": 5e10, "turnover_rate": 3.0, "volume_ratio": 2.0,
        },
    }
    fundflow = {
        "600519": [{"trade_date": "2026-12-28", "main_net_inflow": 1e8, "main_inflow_pct": 5.0,
                    "turnover_rate": 0.9, "volume_ratio": 1.2}],
        "000001": [{"trade_date": "2026-12-28", "main_net_inflow": -2e7, "main_inflow_pct": -1.0,
                    "turnover_rate": 1.3, "volume_ratio": 1.5}],
    }
    events = {
        "600519": [{"trade_date": "2026-12-28", "event_count": 1, "positive_count": 1,
                    "negative_count": 0, "neutral_count": 0,
                    "highlights_json": [{"date": "2026-12-28", "title": "分红公告", "category": "positive"}]}],
        "000002": [{"trade_date": "2026-12-28", "event_count": 2, "positive_count": 0,
                    "negative_count": 2, "neutral_count": 0,
                    "highlights_json": [{"date": "2026-12-28", "title": "警示函公告", "category": "negative"}]}],
    }
    bars = {
        "600519": [
            {"date": f"2026-12-{10 + i:02d}", "open": 100 + i, "high": 102 + i, "low": 99 + i,
             "close": 101 + i, "pre_close": 100 + i, "pct_chg": 1.0, "volume": 1000.0}
            for i in range(10)
        ],
        "000001": [
            {"date": f"2026-12-{10 + i:02d}", "open": 10, "high": 11, "low": 9,
             "close": 10 + (1 if i % 2 else -1), "pre_close": 10,
             "pct_chg": 10.0 if i % 2 else -5.0, "volume": 500.0 + i * 100}
            for i in range(10)
        ],
    }
    ck_rows, pg_rows = mod.build_score_records(
        "A_SHARE", "2026-12-28", meta, fundflow, events, bars, {"600519": 1.8}, 12345
    )
    assert len(ck_rows) == 3 and len(pg_rows) == 3
    by_sym = {r["symbol"]: r for r in ck_rows}
    for row in ck_rows:
        factors = json.loads(row["factors_json"])
        assert factors["disclaimer"] == DISCLAIMER
        assert factors["behavior"]["nature"] == "neutral_style_profile"
        assert factors["weights"] == {"fundamental": 25, "capital": 25, "news": 25, "behavior": 25}
        assert 0.0 <= row["total_score"] <= 100.0
        for word in FORBIDDEN_WORDS:
            assert word not in row["factors_json"]
    assert by_sym["600519"]["news_score"] == 56.0
    assert by_sym["000001"]["news_score"] == 50.0
    assert by_sym["000002"]["news_score"] == 34.0


def test_compute_daily_scores_dry_run_skips_writes_and_refresh(capsys, monkeypatch):
    mod = _load("compute_daily_scores", "scripts/daily/compute_daily_scores.py")

    class FakeConn:
        def cursor(self):
            raise AssertionError("cursor should not be written to")

        def close(self):
            pass

    monkeypatch.setattr(mod, "pg_connect", lambda **kw: FakeConn())
    monkeypatch.setattr(
        mod,
        "_load_pg_inputs",
        lambda conn, mkt, d, req: (
            {"600519": {"industry": "白酒", "is_st": False, "roe": 20.0, "pe_ttm": 20.0,
                        "pb": 5.0, "market_cap": 1e12, "turnover_rate": 1.0, "volume_ratio": 1.2}},
            {},
            {},
        ),
    )
    monkeypatch.setattr(mod, "fetch_ck_behavior_and_vol_ratio", lambda *a, **kw: ({}, {}))
    monkeypatch.setattr(
        mod,
        "ck_insert_body",
        lambda *a, **kw: (_ for _ in ()).throw(AssertionError("CK write forbidden in --dry-run")),
    )
    refreshed: list[str] = []
    monkeypatch.setattr(mod, "refresh_ai_cache", lambda u, t: refreshed.append(u) or True)
    monkeypatch.setenv("HQ_AI_INTERNAL_URL", "http://127.0.0.1:8080")
    monkeypatch.setenv("INTERNAL_TOKEN", "secret-token")

    assert mod.main(["--dry-run", "--symbols", "600519", "--date", "2026-12-28"]) == 0
    summary = json.loads(capsys.readouterr().out)
    assert summary["dry_run"] is True
    assert summary["rows_written"] == 0
    assert summary["symbols_scored"] == 1
    assert summary["cache_refreshed"] is False
    assert summary["disclaimer"] == DISCLAIMER
    assert refreshed == []


def test_compute_daily_scores_apply_triggers_cache_refresh(capsys, monkeypatch):
    mod = _load("compute_daily_scores", "scripts/daily/compute_daily_scores.py")
    pg_execs: list[tuple[str, int]] = []
    ck_writes: list[str] = []

    class FakeCur:
        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def executemany(self, sql, rows):
            pg_execs.append((sql, len(rows)))

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def commit(self):
            pass

        def close(self):
            pass

    monkeypatch.setattr(mod, "pg_connect", lambda **kw: FakeConn())
    monkeypatch.setattr(
        mod,
        "_load_pg_inputs",
        lambda conn, mkt, d, req: (
            {"600519": {"industry": "白酒", "is_st": False, "roe": 20.0, "pe_ttm": 20.0,
                        "pb": 5.0, "market_cap": 1e12, "turnover_rate": 1.0, "volume_ratio": 1.2}},
            {},
            {},
        ),
    )
    monkeypatch.setattr(mod, "fetch_ck_behavior_and_vol_ratio", lambda *a, **kw: ({}, {}))
    monkeypatch.setattr(mod, "ck_insert_body", lambda url, sql, body, **kw: ck_writes.append(sql))
    refreshed: list[tuple[str, str]] = []
    monkeypatch.setattr(mod, "refresh_ai_cache", lambda u, t: refreshed.append((u, t)) or True)
    monkeypatch.setenv("HQ_AI_INTERNAL_URL", "http://127.0.0.1:8080")
    monkeypatch.setenv("INTERNAL_TOKEN", "secret-token")

    assert mod.main(["--symbols", "600519", "--date", "2026-12-28"]) == 0
    summary = json.loads(capsys.readouterr().out)
    assert summary["rows_written"] == 1
    assert summary["cache_refreshed"] is True
    assert len(ck_writes) == 1 and "stock_daily_score" in ck_writes[0]
    assert len(pg_execs) == 1 and "symbol_score_latest" in pg_execs[0][0]
    assert refreshed == [("http://127.0.0.1:8080", "secret-token")]
