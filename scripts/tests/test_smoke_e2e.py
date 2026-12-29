"""Unit tests for the split scripts/ops/smoke package."""
from __future__ import annotations

import argparse
import sys
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts" / "ops"))

from smoke.assertions import (  # noqa: E402
    assert_ai_meta,
    assert_ai_preview_frequency,
    assert_ai_screen,
    assert_dry_run,
    assert_template_preview,
)
from smoke.config import Config  # noqa: E402
from smoke.runner import plan_steps  # noqa: E402
from smoke.transport import CheckFailure  # noqa: E402


def _args(**overrides) -> argparse.Namespace:
    base = {
        "mode": "lite",
        "dry_run": True,
        "timeout": 5.0,
        "pg_host": "",
        "pg_port": 0,
        "ch_url": "",
        "redis_host": "",
        "redis_port": 0,
        "ai_url": "",
        "biz_url": "",
        "notify_url": "",
        "webhook_url": "",
    }
    base.update(overrides)
    return argparse.Namespace(**base)


def test_config_env_overrides_and_plan_names():
    cfg = Config.from_args(
        _args(),
        {
            "HQ_PG_PORT": "24001",
            "HQ_REDIS_PORT": "24002",
            "HQ_CLICKHOUSE_PORT": "24004",
            "HQ_AI_PORT": "24041",
            "HQ_BIZ_PORT": "24026",
            "HQ_NOTIFY_PORT": "24023",
            "HQ_SMOKE_WEBHOOK_URL": "https://example.com/hook",
        },
    )
    assert cfg.pg_port == 24001
    assert cfg.ch_url == "http://127.0.0.1:24004"
    assert cfg.webhook_url == "https://example.com/hook"
    names = [n for n, _ in plan_steps(cfg)]
    assert len(names) == len(set(names))
    assert "service.ai-query.healthz" in names
    assert "service.biz-service.healthz" in names
    assert "service.notify.healthz" in names


def test_contract_validators():
    assert assert_ai_meta({"sort_options": [1], "query_types": [1]})
    assert assert_ai_screen({"symbols": []})
    assert assert_ai_preview_frequency(
        {
            "days": 7,
            "avg_daily": 0.0,
            "max_daily": 0,
            "min_daily": 0,
            "recent": [{"date": "2026-01-01", "hits": 0}],
        }
    )
    assert assert_dry_run(
        {
            "matched": False,
            "currentPrice": None,
            "currentPct": None,
            "currentVolume": None,
            "currentAmount": None,
            "reason": "ok",
        }
    )
    assert assert_template_preview({"rendered": "600519", "sample": {"symbol": "600519"}})

    with pytest.raises(CheckFailure):
        assert_ai_meta({"sort_options": [], "query_types": [1]})
    with pytest.raises(CheckFailure):
        assert_dry_run({"matched": "yes"})
    with pytest.raises(CheckFailure):
        assert_template_preview({"rendered": "", "sample": []})
