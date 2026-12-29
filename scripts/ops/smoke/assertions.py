"""Payload builders and response contract assertions for smoke_e2e."""
from __future__ import annotations

from typing import Any

from .transport import CheckFailure, snippet

AI_CONDITION: dict[str, Any] = {"type": "PRICE_ABOVE", "threshold": 1}
DRY_RUN_REQUIRED_FIELDS = (
    "matched",
    "currentPrice",
    "currentPct",
    "currentVolume",
    "currentAmount",
    "reason",
)


def assert_ai_meta(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("meta data is not object")
    sort_options = data.get("sort_options")
    query_types = data.get("query_types")
    if not isinstance(sort_options, list) or not sort_options:
        raise CheckFailure("meta missing non-empty sort_options")
    if not isinstance(query_types, list) or not query_types:
        raise CheckFailure("meta missing non-empty query_types")
    return f"sort_options={len(sort_options)} query_types={len(query_types)}"


def assert_ai_screen(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("screen data is not object")
    if "symbols" not in data or not isinstance(data["symbols"], list):
        raise CheckFailure("screen missing symbols[]")
    return f"symbols={len(data['symbols'])}"


def assert_ai_preview_frequency(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("preview-frequency data is not object")
    required = ("days", "avg_daily", "max_daily", "min_daily", "recent")
    missing = [k for k in required if k not in data]
    if missing:
        raise CheckFailure(f"preview-frequency missing fields: {','.join(missing)}")
    if not isinstance(data.get("recent"), list):
        raise CheckFailure("preview-frequency recent is not list")
    for item in data["recent"]:
        if not isinstance(item, dict) or "date" not in item or "hits" not in item:
            raise CheckFailure("preview-frequency recent item must contain date/hits")
    return f"days={data.get('days')} avg_daily={data.get('avg_daily')} recent={len(data['recent'])}"


def assert_dry_run(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("dry-run data is not object")
    missing = [k for k in DRY_RUN_REQUIRED_FIELDS if k not in data]
    if missing:
        raise CheckFailure(f"dry-run missing fields: {','.join(missing)}")
    if not isinstance(data.get("matched"), bool):
        raise CheckFailure("dry-run matched must be boolean")
    return f"matched={data['matched']} reason={str(data.get('reason', ''))[:60]}"


def assert_template_preview(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("preview-template data is not object")
    if not isinstance(data.get("rendered"), str):
        raise CheckFailure("preview-template missing rendered string")
    if not isinstance(data.get("sample"), dict):
        raise CheckFailure("preview-template missing sample object")
    return f"rendered={snippet(data['rendered'], 60)}"


def build_dry_run_payload() -> dict[str, Any]:
    return {
        "market": "A_SHARE",
        "symbol": "600519",
        "ruleType": "PRICE_ABOVE",
        "condition": {"threshold": 1},
    }


def build_radar_payload(name: str) -> dict[str, Any]:
    return {
        "name": name,
        "market": "A_SHARE",
        "condition": AI_CONDITION,
        "filters": {},
        "sortBy": "pct_desc",
        "intervalSec": 60,
        "channelPrefer": "webhook",
        "cooldownSec": 300,
        "tradingHoursOnly": False,
        "endpointIds": [],
    }


def build_template_payload() -> dict[str, Any]:
    return {
        "endpointType": "webhook",
        "templateBody": "{{symbol}}|{{name}}|{{price}}|{{pct}}|{{hit_reason}}",
    }


def build_preview_frequency_payload() -> dict[str, Any]:
    return {
        "condition": AI_CONDITION,
        "filters": {},
        "market": "A_SHARE",
        "days": 7,
    }
