"""Tests for ops, reconciliation, and regression scripts."""
from __future__ import annotations

import importlib.util
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))


def _load(name: str, rel: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / rel)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def test_replay_kafka_ticks_flags_and_canonical_keys(capsys):
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")
    parser = mod.build_parser()
    args = parser.parse_args([])
    assert args.dry_run is True and args.group.startswith("replay-")
    assert parser.parse_args(["--apply"]).dry_run is False
    # --no-dry-run was removed in zero-compat release
    try:
        parser.parse_args(["--no-dry-run"])
    except SystemExit:
        pass
    else:
        raise AssertionError("--no-dry-run should be rejected")

    assert mod.main(["--dry-run", "--limit", "3"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["event"] == "replay_audit"
    assert "elapsed_ms" in payload and "duration_ms" not in payload


def test_replay_dlq_supports_dry_run_and_native_boolean():
    mod = _load("replay_dlq", "scripts/ops/replay_dlq.py")
    args = mod.build_parser().parse_args(["--mode", "radar", "--dry-run"])
    assert args.apply is False

    seen: list[str] = []

    class FakeCur:
        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def execute(self, sql, params=None):
            seen.append(sql)

        def fetchall(self):
            return []

    class FakeConn:
        def cursor(self):
            return FakeCur()

    mod.inspect_radar_failures(FakeConn(), 10)
    assert "delivered = FALSE" in seen[0]


def test_kline_reconcile_canonical_periods_and_report_dir(tmp_path, monkeypatch):
    mod = _load("kline_reconcile", "scripts/reconcile/kline_reconcile.py")
    assert not hasattr(mod, "aggregate_bars")
    assert not hasattr(mod, "PERIOD_ALIASES")
    assert mod.parse_periods("1m, 5m, 1d") == ["1m", "5m", "1d"]

    try:
        mod.parse_periods("1h")
    except ValueError:
        pass
    else:
        raise AssertionError("period alias 1h should be rejected")

    day_ms = 1767225600000
    monkeypatch.setattr(mod.time, "sleep", lambda _: None)
    monkeypatch.setattr(
        mod,
        "fetch_source_period",
        lambda sym, days, period="1d", fqt=0: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}},
    )
    monkeypatch.setattr(
        mod,
        "fetch_source_daily",
        lambda sym, days, fqt: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}},
    )
    monkeypatch.setattr(
        mod,
        "ck_period",
        lambda base, sym, days, period="1d", **kw: (
            {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.6}} if period == "1d" else {}
        ),
    )
    rc = mod.main(["--symbols", "600000", "--days", "1", "--periods", "1m,1d", "--report-dir", str(tmp_path)])
    assert rc == 0
    reports = list(tmp_path.glob("report-*.json"))
    assert len(reports) == 1
    report = json.loads(reports[0].read_text(encoding="utf-8"))
    assert report["period_summaries"]["1d"]["issues"] == 1
    assert report["period_summaries"]["1m"]["missing_in_ck"] == 1


def test_run_regression_handles_unknown_result_as_none():
    mod = _load("run_regression", "scripts/daily/run_regression.py")
    assert mod.evaluate_case_output('{"type":"UNKNOWN","mode":"unsupported","explain":"nope"}') is None
    assert mod.evaluate_case_output('{"type":"PRICE_ABOVE","threshold":10}') == {
        "type": "PRICE_ABOVE",
        "threshold": 10.0,
    }
