"""Tests for daily indicator calculation, symbol metadata sync, backfill scripts, and _lib/ck."""
from __future__ import annotations

import datetime
import importlib.util
import json
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

from scripts._lib.ck import ClickHouseSecurityError, basic_auth_header, validate_ck_url  # noqa: E402


def _load(name: str, rel: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / rel)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def _make_bars(closes: list[float], volumes: list[float] | None = None) -> list[dict]:
    start = datetime.date(2026, 6, 1)
    vols = volumes or [1_000_000.0] * len(closes)
    bars = []
    for i, c in enumerate(closes):
        prev = closes[i - 1] if i > 0 else c
        pct = ((c - prev) / prev * 100.0) if prev > 0 else 0.0
        bars.append(
            {
                "date": (start + datetime.timedelta(days=i)).isoformat(),
                "open": round(c * 0.99, 4),
                "high": round(c * 1.01, 4),
                "low": round(c * 0.98, 4),
                "close": c,
                "pct_chg": round(pct, 4),
                "volume": vols[i],
                "amount": round(c * vols[i], 2),
            }
        )
    return bars


def test_compute_daily_indicators_trend_macd_and_chunked_tsv(capsys, monkeypatch):
    mod = _load("compute_daily_indicators", "scripts/daily/compute_daily_indicators.py")
    assert not hasattr(mod, "compute_indicators_for_series")

    closes = [10.0 + i * 0.25 for i in range(65)]
    vols = [1_000_000.0] * 64 + [2_500_000.0]
    rows = mod.compute_indicators_for_symbol("A_SHARE", "600519", _make_bars(closes, vols), emit_last_n=1)
    assert rows[-1]["ma_bull"] == 1 and rows[-1]["is_new_high_60d"] == 1 and rows[-1]["vol_ratio_5d"] == 2.5

    rebound = [30.0 - i * 0.25 for i in range(35)] + [21.5, 22.4, 23.8, 25.5, 27.6, 30.0]
    macd_rows = mod.compute_indicators_for_symbol("A_SHARE", "000001", _make_bars(rebound), emit_last_n=10)
    assert any(r["macd_cross"] == 1 for r in macd_rows)

    queries: list[tuple[str, dict[str, str]]] = []

    class FakeCH:
        def __init__(self, *a, **kw):
            pass

        def query_tsv(self, sql, params):
            queries.append((sql, params))
            if "SELECT DISTINCT symbol" in sql:
                return [f"{i:06d}" for i in range(1, 252)]
            return [
                "\t".join(
                    [
                        "600519",
                        b["date"],
                        str(b["open"]),
                        str(b["high"]),
                        str(b["low"]),
                        str(b["close"]),
                        str(b["pct_chg"]),
                        str(b["volume"]),
                        str(b["amount"]),
                    ]
                )
                for b in _make_bars([10.0 + i for i in range(10)])
            ]

        def execute(self, sql, body=None, params=None):
            pass

    monkeypatch.setattr(mod, "CHClient", FakeCH)
    monkeypatch.setattr(sys, "argv", ["compute_daily_indicators.py", "--days", "1", "--dry-run"])
    assert mod.main() == 0
    summary = json.loads(capsys.readouterr().out)
    assert "symbols_covered" in summary and "covered_symbols" not in summary
    assert "elapsed_ms" in summary and "duration_ms" not in summary
    assert len(queries) == 3  # 1 DISTINCT symbol query + 2 chunks (250 + 1)
    assert all("FORMAT TabSeparated" in sql for sql, _ in queries)


def test_rollup_kline_to_daily_filters_begin_ts_and_dedups():
    mod = _load("compute_daily_indicators", "scripts/daily/compute_daily_indicators.py")
    captured: list[tuple[str, dict[str, str] | None]] = []

    class FakeCH:
        def execute(self, sql, body=None, params=None):
            captured.append((sql, params))

    mod.rollup_kline_to_daily(FakeCH(), "A_SHARE", "2026-10-10")
    assert len(captured) == 1
    sql, params = captured[0]
    assert "begin_ts >= {since_ms:Int64}" in sql
    assert "argMax(volume, ingest_version)" in sql
    assert "argMax(amount, ingest_version)" in sql
    assert "GROUP BY market, symbol, begin_ts" in sql
    assert params is not None and params["d0"] == "2026-10-10"
    expected_ms = mod._date_to_shanghai_ms("2026-09-20")
    assert int(params["since_ms"]) == expected_ms


def test_compute_daily_indicators_boundaries_consec_and_macd_gate():
    mod = _load("compute_daily_indicators", "scripts/daily/compute_daily_indicators.py")
    rows5 = mod.compute_indicators_for_symbol("A_SHARE", "600000", _make_bars([1, 2, 3, 4, 5]), emit_last_n=5)
    assert rows5[-1]["ma5"] == 3.0 and rows5[-1]["ma10"] == 0.0 and rows5[-1]["vol_ratio_5d"] == 0.0

    rows6 = mod.compute_indicators_for_symbol(
        "A_SHARE", "600000", _make_bars([1, 2, 3, 4, 5, 6], [100, 100, 100, 100, 100, 200]), emit_last_n=1
    )
    assert rows6[-1]["vol_ratio_5d"] == 2.0

    bars = _make_bars([10, 9, 8, 9, 9, 8])
    for i, pct in enumerate([0.0, -10.0, -11.0, 11.0, 0.0, -11.0]):
        bars[i]["pct_chg"] = pct
    rows = mod.compute_indicators_for_symbol("A_SHARE", "600000", bars, emit_last_n=6)
    assert [r["consec_down_days"] for r in rows] == [0, 1, 2, 0, 0, 1]
    assert rows[3]["consec_up_days"] == 1 and rows[4]["consec_up_days"] == 0

    closes = [10.0 + (1.5 if i % 2 else -1.0) * (i / 10.0) for i in range(30)]
    macd_rows = mod.compute_indicators_for_symbol("A_SHARE", "600000", _make_bars(closes), emit_last_n=30)
    assert all(r["macd_cross"] == 0 for r in macd_rows[:25])


def test_sync_symbol_meta_batch_coalesce_fundflow_and_deactivate(monkeypatch):
    mod = _load("sync_symbol_meta", "scripts/backfill/sync_symbol_meta.py")
    assert mod.parse_list_date(20010827) == "2001-08-27"
    assert mod.parse_list_date("19991231") == "1999-12-31"
    assert mod.parse_list_date(19800101) is None
    assert mod.parse_list_date(True) is None
    assert mod.derive_is_st("*ST某某") is True
    assert mod.derive_is_st("贵州茅台") is False
    assert mod.num_or_none(True) is None
    assert mod.num_or_none(float("nan")) is None
    assert mod.num_or_none(float("inf")) is None
    assert mod.num_or_none(12.5) == 12.5
    assert "COALESCE(EXCLUDED.turnover_rate, symbol_meta.turnover_rate)" in mod.UPSERT
    assert "COALESCE(EXCLUDED.main_net_inflow, symbol_meta.main_net_inflow)" in mod.UPSERT
    assert "symbol_fundflow_daily" in mod.UPSERT_FUNDFLOW

    calls: list[tuple[str, str, int]] = []
    connect_kwargs: dict[str, object] = {}

    class FakeCur:
        rowcount = 2

        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def executemany(self, sql, rows):
            calls.append(("executemany", sql, len(rows)))

        def execute(self, sql, params=None):
            calls.append(("execute", sql, len(params[1]) if params else 0))

    class FakeConn:
        def cursor(self):
            return FakeCur()

        def commit(self):
            pass

        def close(self):
            pass

    monkeypatch.setattr(mod, "pg_connect", lambda **kw: (connect_kwargs.update(kw), FakeConn())[1])
    big_diff = [{"f12": f"{600000 + i:06d}", "f14": f"S{i}", "f62": 100.0} for i in range(4001)]
    monkeypatch.setattr(mod, "fetch_page", lambda page, size: {"data": {"total": 4001, "diff": big_diff}})
    monkeypatch.setattr(sys, "argv", ["sync_symbol_meta.py", "--page-size", "5000", "--gap", "0"])
    mod.main()
    assert connect_kwargs.get("require_password") is True
    assert any(kind == "executemany" and "symbol_meta" in sql and n == 4001 for kind, sql, n in calls)
    assert any(kind == "executemany" and "symbol_fundflow_daily" in sql and n == 4001 for kind, sql, n in calls)
    assert any(kind == "execute" and "SET status = 0" in sql and n == 4001 for kind, sql, n in calls)


def test_baostock_normalizes_iso_dates_and_atomic_save(tmp_path, monkeypatch):
    mod = _load("baostock_5m", "scripts/backfill/baostock_5m.py")
    assert mod.normalize_iso_date("20260905") == "2026-09-05"
    assert mod.normalize_iso_date("2026-09-05") == "2026-09-05"
    assert mod.normalize_iso_date("bad-date") is None

    target = tmp_path / "progress.json"
    monkeypatch.setattr(mod, "PROGRESS_FILE", target)
    replaced: list[tuple[str, str]] = []
    real_replace = mod.os.replace

    def _track_replace(src, dst):
        replaced.append((str(src), str(dst)))
        real_replace(src, dst)

    monkeypatch.setattr(mod.os, "replace", _track_replace)
    mod.save_progress({"sh.600000": {"done_until": "2026-12-28"}})
    assert len(replaced) == 1
    assert replaced[0][1] == str(target)
    assert json.loads(target.read_text(encoding="utf-8")) == {"sh.600000": {"done_until": "2026-12-28"}}


def test_eastmoney_1m_exits_nonzero_on_total_failure_and_uses_shanghai_tz(monkeypatch):
    mod = _load("eastmoney_1m", "scripts/backfill/eastmoney_1m.py")
    monkeypatch.setattr(
        mod,
        "external_get_json_multi",
        lambda urls, hosts: {"data": {"klines": ["2026-01-01 09:31,10.0,10.5,10.6,9.9,100,105000"]}},
    )
    bars = mod.fetch_klines("600000", 1)
    expected_close = int(
        datetime.datetime(2026, 1, 1, 9, 31, tzinfo=datetime.timezone(datetime.timedelta(hours=8))).timestamp() * 1000
    )
    assert bars[0]["begin_ts"] == expected_close - 60_000

    monkeypatch.setattr(mod, "fetch_klines", lambda sym, days: (_ for _ in ()).throw(RuntimeError("boom")))
    assert mod.main(["--symbols", "600000,000001", "--gap", "0"]) == 1


def test_ck_lib_header_auth_and_cluster_guard(monkeypatch):
    hdr = basic_auth_header("u", "p")
    assert hdr["Authorization"].startswith("Basic ")
    assert validate_ck_url("http://127.0.0.1:23004") == "http://127.0.0.1:23004"
    monkeypatch.delenv("HQ_CK_ALLOW_CLUSTER", raising=False)
    with pytest.raises(ClickHouseSecurityError):
        validate_ck_url("http://clickhouse.infra.svc.cluster.local:8123")
    assert (
        validate_ck_url("http://clickhouse.infra.svc.cluster.local:8123", allow_cluster=True)
        == "http://clickhouse.infra.svc.cluster.local:8123"
    )
