"""P1-03 脚本切片回归测试：受控 Kafka 回放 / 多周期对账 / 日频指标边界与摘要。"""
from __future__ import annotations

import datetime
import importlib.util
import json
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[4]


def _load(name: str, rel: str):
    spec = importlib.util.spec_from_file_location(name, ROOT / rel)
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    sys.modules[name] = mod
    spec.loader.exec_module(mod)
    return mod


def _last_day_bars(closes: list[float], volumes: list[float] | None = None) -> list[dict]:
    start = datetime.date(2026, 6, 1)
    vols = volumes or [1000.0] * len(closes)
    bars = []
    for i, close in enumerate(closes):
        prev = closes[i - 1] if i > 0 else close
        pct = ((close - prev) / prev * 100.0) if prev else 0.0
        bars.append({
            "date": (start + datetime.timedelta(days=i)).isoformat(),
            "open": close, "high": close, "low": close, "close": close,
            "pct_chg": pct, "volume": vols[i], "amount": close * vols[i],
        })
    return bars


def test_replay_parser_defaults_group_prefix_and_timestamps():
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")
    parser = mod.build_parser()
    args = parser.parse_args([])
    assert args.dry_run is True
    assert args.topic == "tick_raw"
    assert args.group.startswith("replay-")
    args2 = parser.parse_args(["--group", "audit", "--target-topic", "tick_replay", "--rate", "10", "--limit", "5"])
    assert args2.group == "replay-audit"
    assert args2.target_topic == "tick_replay"
    args3 = parser.parse_args(["--apply"])
    assert args3.dry_run is False

    assert mod.ensure_replay_group("audit") == "replay-audit"
    assert mod.ensure_replay_group("replay-audit") == "replay-audit"
    assert mod.parse_timestamp_ms("1767225600000") == 1767225600000
    assert mod.parse_timestamp_ms("1767225600") == 1767225600000
    assert mod.parse_timestamp_ms("2026-01-01T00:00:00Z") == 1767225600000


def test_replay_execute_dry_run_and_apply_filter_limit_rate():
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")
    messages = [
        mod.ReplayMessage(key=b"a", value=b"1", timestamp_ms=1000),
        mod.ReplayMessage(key=b"b", value=b"2", timestamp_ms=2000),
        mod.ReplayMessage(key=b"c", value=b"3", timestamp_ms=3000),
    ]
    cfg = mod.ReplayConfig(topic="tick_raw", target_topic="tick_copy", group="audit",
                           from_ms=1500, to_ms=3000, limit=1, rate=100.0, dry_run=True)
    audit = mod.execute_replay(cfg, messages=messages, sleep=lambda _: None)
    assert audit["dry_run"] is True
    assert audit["group"] == "replay-audit"
    assert audit["target_topic"] == "tick_copy"
    assert audit["scanned"] == 2
    assert audit["matched"] == 1
    assert audit["filtered_out"] == 1
    assert audit["produced"] == 0
    assert audit["would_produce"] == 1
    assert audit["status"] == "dry_run"

    produced: list[tuple[bytes, str]] = []
    cfg_apply = mod.ReplayConfig(topic="tick_raw", group="replay-audit", from_ms=1500,
                                 to_ms=3000, limit=2, dry_run=False)
    audit2 = mod.execute_replay(
        cfg_apply,
        messages=messages,
        sink=lambda m, target: produced.append((m.value, target)),
        sleep=lambda _: None,
    )
    assert audit2["produced"] == 2
    assert audit2["status"] == "ok"
    assert produced == [(b"2", "tick_raw"), (b"3", "tick_raw")]
    assert audit2["group"].startswith("replay-")


def test_replay_main_dry_run_offline_emits_json(capsys):
    mod = _load("replay_kafka_ticks", "scripts/ops/replay_kafka_ticks.py")
    assert mod.main(["--dry-run", "--limit", "3"]) == 0
    payload = json.loads(capsys.readouterr().out)
    assert payload["event"] == "replay_audit"
    assert payload["dry_run"] is True
    assert payload["group"].startswith("replay-")
    assert payload["produced"] == 0


def test_kline_reconcile_parse_periods_and_compare_and_aggregate():
    mod = _load("kline_reconcile_test", "scripts/reconcile/kline_reconcile.py")
    assert "toDateTime(intDiv(begin_ts,1000),'Asia/Shanghai')" in mod.PERIOD_SQL
    assert "'Asia/Shanghai'" in mod.DAILY_SQL
    assert mod.parse_periods("") == ["1d"]
    assert mod.parse_periods("1m, 5m,15m,60m,1d,5m") == ["1m", "5m", "15m", "60m", "1d"]
    assert mod.parse_periods("1h,1") == ["60m", "1m"]
    try:
        mod.parse_periods("2m")
    except ValueError:
        pass
    else:
        raise AssertionError("expected unsupported period error")

    src = {1000: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}}
    dst = {1000: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.6}}
    issues = mod.compare("600000", src, dst, period="1m")
    assert len(issues) == 1
    assert issues[0]["period"] == "1m"
    assert issues[0]["type"] == "mismatch_close"

    missing = mod.compare("600000", src, {}, period="1d")
    assert missing[0]["type"] == "missing_in_ck"

    bars = {
        0: {"open": 1.0, "high": 3.0, "low": 0.5, "close": 2.0},
        1000: {"open": 2.0, "high": 4.0, "low": 1.0, "close": 3.0},
        2000: {"open": 3.0, "high": 5.0, "low": 2.0, "close": 4.0},
    }
    agg = mod.aggregate_bars(bars, 2000)
    assert agg[0] == {"open": 1.0, "high": 4.0, "low": 0.5, "close": 3.0}
    assert agg[2000] == {"open": 3.0, "high": 5.0, "low": 2.0, "close": 4.0}


def test_kline_reconcile_main_multi_period_report(tmp_path, monkeypatch):
    mod = _load("kline_reconcile_main_test", "scripts/reconcile/kline_reconcile.py")
    monkeypatch.setattr(mod, "REPORT_DIR", tmp_path)
    monkeypatch.setattr(mod.time, "sleep", lambda _: None)
    day_ms = 1767225600000
    monkeypatch.setattr(mod, "fetch_source_period",
                        lambda sym, days, period="1d", fqt=0: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}})
    monkeypatch.setattr(mod, "fetch_source_daily",
                        lambda sym, days, fqt: {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.5}})
    monkeypatch.setattr(mod, "ck_period",
                        lambda base, sym, days, period="1d": {day_ms: {"open": 1.0, "high": 2.0, "low": 0.5, "close": 1.6}} if period == "1d" else {})
    rc = mod.main(["--symbols", "600000", "--days", "1", "--periods", "1m,5m,1d"])
    assert rc == 0
    reports = list(tmp_path.glob("report-*.json"))
    assert len(reports) == 1
    report = json.loads(reports[0].read_text(encoding="utf-8"))
    assert report["periods"] == ["1m", "5m", "1d"]
    assert set(report["period_summaries"]) == {"1m", "5m", "1d"}
    assert report["period_summaries"]["1d"]["issues"] == 1
    assert report["period_summaries"]["1m"]["missing_in_ck"] == 1
    assert "refill" in report and report["refill"] == ["600000"]


def test_compute_daily_indicators_boundaries_and_consec_and_macd_gate():
    mod = _load("compute_daily_indicators_test", "scripts/daily/compute_daily_indicators.py")
    # 5 根 boundary：ma5 精确，ma10=0，vol_ratio_5d 尚无前 5 日均量
    rows5 = mod.compute_indicators_for_symbol("A_SHARE", "600000", _last_day_bars([1, 2, 3, 4, 5]), emit_last_n=5)
    assert rows5[-1]["ma5"] == 3.0
    assert rows5[-1]["ma10"] == 0.0
    assert rows5[-1]["vol_ratio_5d"] == 0.0
    # 6 根：前 5 日均量 100，当日 200 -> 2.0
    rows6 = mod.compute_indicators_for_symbol(
        "A_SHARE", "600000", _last_day_bars([1, 2, 3, 4, 5, 6], [100, 100, 100, 100, 100, 200]), emit_last_n=1)
    assert rows6[-1]["vol_ratio_5d"] == 2.0

    # 连跌在上涨/平盘后必须清零，不能沿用旧计数
    bars = _last_day_bars([10, 9, 8, 9, 9, 8])
    bars[1]["pct_chg"] = -10.0
    bars[2]["pct_chg"] = -11.0
    bars[3]["pct_chg"] = 11.0
    bars[4]["pct_chg"] = 0.0
    bars[5]["pct_chg"] = -11.0
    rows = mod.compute_indicators_for_symbol("A_SHARE", "600000", bars, emit_last_n=6)
    assert [r["consec_down_days"] for r in rows] == [0, 1, 2, 0, 0, 1]
    assert rows[2]["consec_up_days"] == 0
    assert rows[3]["consec_up_days"] == 1
    assert rows[4]["consec_up_days"] == 0

    # MACD 至少 26 根 bar 后才允许判定交叉
    closes = [10.0 + (1.5 if i % 2 else -1.0) * (i / 10.0) for i in range(30)]
    macd_rows = mod.compute_indicators_for_symbol("A_SHARE", "600000", _last_day_bars(closes), emit_last_n=30)
    assert all(r["macd_cross"] == 0 for r in macd_rows[:25])


def test_compute_daily_indicators_summary_and_missing_warning(capsys, monkeypatch):
    mod = _load("compute_daily_indicators_summary_test", "scripts/daily/compute_daily_indicators.py")
    start = datetime.date(2026, 1, 1)
    rows = []
    for i in range(10):
        rows.append({"symbol": "600519", "date": (start + datetime.timedelta(days=i)).isoformat(),
                     "open": 10.0 + i, "high": 11.0 + i, "low": 9.0 + i,
                     "close": 10.0 + i, "pct_chg": 1.0, "volume": 1000.0, "amount": 10000.0})

    class FakeCH:
        def __init__(self, *a, **kw):
            self.executed = 0

        def query_json(self, sql, params):
            return rows

        def execute(self, sql, body=None, params=None):
            self.executed += 1

    monkeypatch.setattr(mod, "CHClient", FakeCH)
    monkeypatch.setattr(sys, "argv", ["compute_daily_indicators.py", "--symbols", "600519,000001", "--days", "1", "--dry-run"])
    assert mod.main() == 0
    summary = json.loads(capsys.readouterr().out)
    assert summary["event"] == "daily_indicators_summary"
    assert summary["dry_run"] is True
    assert summary["symbols_covered"] == 1
    assert summary["rows_computed"] == 1
    assert summary["rows_written"] == 0
    assert summary["elapsed_ms"] >= 0
    assert summary["missing_symbols"] == ["000001"]
    assert summary["insufficient_history"][0]["symbol"] == "600519"
    assert summary["warning_count"] >= 2
    assert len(summary.get("samples", [])) == 1
