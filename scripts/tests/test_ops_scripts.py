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
    fqt1_calls: list[str] = []
    monkeypatch.setattr(mod.time, "sleep", lambda _: None)
    monkeypatch.setattr(
        mod,
        "fetch_source_period",
        lambda sym, days, period="1d", fqt=0: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}},
    )
    monkeypatch.setattr(
        mod,
        "fetch_source_daily",
        lambda sym, days, fqt: (
            fqt1_calls.append(sym),
            {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}},
        )[1],
    )
    monkeypatch.setattr(
        mod,
        "ck_period",
        lambda base, sym, days, period="1d", **kw: (
            {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.6}} if period == "1d" else {}
        ),
    )
    rc = mod.main(["--symbols", "600000", "--days", "1", "--periods", "1m,1d", "--report-dir", str(tmp_path)])
    assert rc == 1
    assert fqt1_calls == []  # fqt=1 must not be fetched when CK already has 1d rows
    assert "begin_ts >= {since_ms:Int64}" in mod.DAILY_SQL
    assert "begin_ts >= {since_ms:Int64}" in mod.PERIOD_SQL
    reports = list(tmp_path.glob("report-*.json"))
    assert len(reports) == 1
    report = json.loads(reports[0].read_text(encoding="utf-8"))
    assert report["period_summaries"]["1d"]["issues"] == 1
    assert report["period_summaries"]["1m"]["missing_in_ck"] == 1

    # Clean match returns 0
    monkeypatch.setattr(
        mod,
        "ck_period",
        lambda base, sym, days, period="1d", **kw: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}},
    )
    assert mod.main(["--symbols", "600000", "--days", "1", "--periods", "1d", "--report-dir", str(tmp_path)]) == 0


def test_replay_execute_dry_run_and_apply_filter_limit_rate():
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")
    assert mod.ensure_replay_group("audit") == "replay-audit"
    assert mod.parse_timestamp_ms("1767225600000") == 1767225600000
    assert mod.parse_timestamp_ms("1767225600") == 1767225600000
    assert mod.parse_timestamp_ms("2026-01-01T00:00:00Z") == 1767225600000

    messages = [
        mod.ReplayMessage(key=b"a", value=b"1", timestamp_ms=1000),
        mod.ReplayMessage(key=b"b", value=b"2", timestamp_ms=2000),
        mod.ReplayMessage(key=b"c", value=b"3", timestamp_ms=3000),
    ]
    cfg = mod.ReplayConfig(
        topic="tick_raw", target_topic="tick_copy", group="audit",
        from_ms=1500, to_ms=3000, limit=1, rate=100.0, dry_run=True,
    )
    audit = mod.execute_replay(cfg, messages=messages, sleep=lambda _: None)
    assert audit["scanned"] == 2 and audit["matched"] == 1 and audit["would_produce"] == 1

    produced: list[tuple[bytes, str]] = []
    cfg_same_blocked = mod.ReplayConfig(topic="tick_raw", group="replay-audit", dry_run=False)
    try:
        cfg_same_blocked.validate()
    except ValueError:
        pass
    else:
        raise AssertionError("same-topic live replay should be rejected without allow_same_topic")

    cfg_apply = mod.ReplayConfig(
        topic="tick_raw", group="replay-audit", from_ms=1500, to_ms=3000, limit=2,
        dry_run=False, allow_same_topic=True,
    )
    audit2 = mod.execute_replay(
        cfg_apply, messages=messages, sink=lambda m, target: produced.append((m.value, target)), sleep=lambda _: None
    )
    assert audit2["produced"] == 2 and audit2["status"] == "ok"
    assert produced == [(b"2", "tick_raw"), (b"3", "tick_raw")]


def test_replay_resolve_start_and_watermarks_uses_offsets_for_times():
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")

    class FakeTP:
        def __init__(self, topic, partition, offset=-1):
            self.topic = topic
            self.partition = partition
            self.offset = offset

    class FakeMeta:
        def __init__(self):
            self.topics = {"tick_raw": type("T", (), {"partitions": {0: object(), 1: object()}})()}

    class FakeConsumer:
        def __init__(self):
            self.offsets_called = False

        def list_topics(self, topic, timeout=10.0):
            return FakeMeta()

        def get_watermark_offsets(self, tp, timeout=10.0):
            return (0, 10) if tp.partition == 0 else (5, 20)

        def offsets_for_times(self, tps, timeout=10.0):
            self.offsets_called = True
            return [FakeTP(tps[0].topic, 0, 4), FakeTP(tps[1].topic, 1, -1)]

    consumer = FakeConsumer()
    start_tps, watermarks = mod.resolve_start_and_watermarks(consumer, "tick_raw", 123456, FakeTP)
    assert consumer.offsets_called is True
    assert watermarks == {0: 10, 1: 20}
    assert [(tp.partition, tp.offset) for tp in start_tps] == [(0, 4), (1, 20)]


def test_kline_reconcile_compare_mismatch_and_missing():
    mod = _load("kline_reconcile", "scripts/reconcile/kline_reconcile.py")
    src = {1000: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}}
    issues = mod.compare("600000", src, {1000: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.6}}, period="1m")
    assert len(issues) == 1 and issues[0]["type"] == "mismatch_close"
    missing = mod.compare("600000", src, {}, period="1d")
    assert missing[0]["type"] == "missing_in_ck"


def test_run_regression_handles_unknown_result_as_none():
    mod = _load("run_regression", "scripts/daily/run_regression.py")
    assert mod.evaluate_case_output('{"type":"UNKNOWN","mode":"unsupported","explain":"nope"}') is None
    assert mod.evaluate_case_output('{"type":"PRICE_ABOVE","threshold":10}') == {
        "type": "PRICE_ABOVE",
        "threshold": 10.0,
    }
