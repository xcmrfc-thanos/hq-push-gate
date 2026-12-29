"""Unit tests for domain condition whitelist, normalization, and shared fixtures."""
from __future__ import annotations

import json
from pathlib import Path

import pytest

from app.domain.condition import (
    _LEAF_MODELS,
    AboveMa,
    AmplitudeAbove,
    ConditionGroup,
    ConditionShapeError,
    ConsecDown,
    ConsecUp,
    LimitUp,
    MaBull,
    MacdDeath,
    MacdGolden,
    NewHigh,
    PctChange,
    PriceAbove,
    PriceBelow,
    PriceRange,
    RsiAbove,
    RsiBelow,
    UnknownResult,
    VolRatioAbove,
    _extract_json,
    cache_key,
    has_amplitude_condition,
    has_indicator_condition,
    parse_condition,
    to_json,
)


def test_parse_valid_and_all_20_types():
    assert len(_LEAF_MODELS) == 20
    assert parse_condition('{"type":"PRICE_ABOVE","threshold":12.5}') == PriceAbove(threshold=12.5)
    assert parse_condition({"type": "PRICE_BELOW", "threshold": 5}) == PriceBelow(threshold=5)
    assert parse_condition('{"type":"PRICE_RANGE","low":10,"high":20}') == PriceRange(low=10, high=20)
    assert isinstance(parse_condition({"type": "MA_BULL"}), MaBull)
    assert isinstance(parse_condition({"type": "MACD_GOLDEN"}), MacdGolden)
    assert isinstance(parse_condition({"type": "MACD_DEATH"}), MacdDeath)
    assert isinstance(parse_condition({"type": "NEW_HIGH", "period": "60"}), NewHigh)
    assert isinstance(parse_condition({"type": "CONSEC_UP", "days": 4}), ConsecUp)
    assert isinstance(parse_condition({"type": "CONSEC_DOWN", "days": 3}), ConsecDown)
    assert isinstance(parse_condition({"type": "RSI_BELOW", "threshold": 25}), RsiBelow)
    assert isinstance(parse_condition({"type": "RSI_ABOVE", "threshold": 70}), RsiAbove)
    assert isinstance(parse_condition({"type": "ABOVE_MA", "period": "60"}), AboveMa)
    assert isinstance(parse_condition({"type": "VOL_RATIO_ABOVE", "threshold": 2.5}), VolRatioAbove)
    assert isinstance(parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 5.0}), AmplitudeAbove)
    lu = parse_condition({"type": "LIMIT_UP"})
    assert isinstance(lu, LimitUp) and lu.threshold == 9.8


def test_parse_rejects_outside_whitelist_and_bounds():
    for bad in [
        '{"type":"INDICATOR","indicator":"RSI","op":">","value":80}',
        '{"type":"PRICE_ABOVE"}',
        '{"type":"PRICE_ABOVE","threshold":-1}',
        '{"type":"PRICE_RANGE","low":20,"high":10}',
        '{"type":"EVIL","threshold":"1; DROP TABLE tick_local"}',
        "not json at all",
        '{"type":"PRICE_ABOVE","threshold":NaN}',
        {"type": "ABOVE_MA", "period": 30},
        {"type": "VOL_RATIO_ABOVE", "threshold": 0},
        {"type": "AMPLITUDE_ABOVE", "threshold": 100.1},
        {"type": "CONSEC_DOWN", "days": 1},
        {"type": "LIMIT_UP", "threshold": 0},
    ]:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_pct_change_normalization_and_conflicts():
    assert parse_condition('{"type":"PCT_CHANGE","threshold":-5}') == PctChange(threshold=5, direction="down")
    assert parse_condition('{"type":"PCT_CHANGE","threshold":5,"direction":"up"}') == PctChange(
        threshold=5, direction="up"
    )
    assert to_json(parse_condition('{"type":"PCT_CHANGE","threshold":3}')) == '{"type":"PCT_CHANGE","threshold":3.0}'
    for bad in [
        '{"type":"PCT_CHANGE","threshold":-5,"direction":"up"}',
        '{"type":"PCT_CHANGE","threshold":0}',
        '{"type":"PCT_CHANGE","threshold":101}',
        '{"type":"PCT_CHANGE","threshold":5,"limit":true}',
        '{"type":"PCT_CHANGE","threshold":5,"limit":true,"direction":"both"}',
    ]:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_overlay_fields_and_unknown_truncation():
    cond = parse_condition(
        '{"type":"PRICE_ABOVE","threshold":12.5,"once":true,"session":"open","expire_at":1730000000000}'
    )
    assert cond.once is True and cond.session == "open" and cond.expire_at == 1730000000000
    assert '"once":true' in to_json(cond).replace(" ", "")
    assert to_json(PriceAbove(threshold=12.5)) == '{"type":"PRICE_ABOVE","threshold":12.5}'

    unk = parse_condition({"type": "UNKNOWN", "mode": "explain", "explain": "x" * 1000})
    assert isinstance(unk, UnknownResult) and len(unk.explain or "") == 500


def test_group_parse_depth_and_shape_errors():
    g = parse_condition(
        '{"all":[{"type":"PCT_CHANGE","threshold":5,"direction":"up"},{"type":"PRICE_ABOVE","threshold":10}]}'
    )
    assert isinstance(g, ConditionGroup) and len(g.all or []) == 2
    nested = parse_condition(
        '{"any":[{"type":"VOLUME_ABOVE","threshold":1e6},'
        '{"all":[{"type":"PRICE_ABOVE","threshold":1},{"type":"PRICE_BELOW","threshold":2}]}]}'
    )
    assert isinstance(nested, ConditionGroup) and nested.any is not None

    with pytest.raises(ConditionShapeError):
        parse_condition({"all": [123]})
    depth3 = '{"all":[{"all":[{"all":[{"type":"PRICE_ABOVE","threshold":1}]}]}]}'
    for bad in [
        depth3,
        '{"all":[]}',
        '{"all":[],"any":[]}',
        '{"all":[' + ",".join(['{"type":"PRICE_ABOVE","threshold":1}'] * 11) + "]}",
        '{"type":"PRICE_ABOVE","threshold":1,"all":[]}',
    ]:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_has_indicator_and_amplitude_helpers():
    for ctype in ("ABOVE_MA", "VOL_RATIO_ABOVE", "CONSEC_DOWN", "MACD_DEATH", "MA_BULL"):
        extra = {"threshold": 2} if ctype == "VOL_RATIO_ABOVE" else ({"days": 3} if ctype == "CONSEC_DOWN" else {})
        assert has_indicator_condition(parse_condition({"type": ctype, **extra})) is True
    assert has_indicator_condition(parse_condition({"type": "AMPLITUDE_ABOVE", "threshold": 4})) is False
    assert has_indicator_condition(parse_condition({"type": "LIMIT_UP"})) is False

    nested_amp = parse_condition(
        {"all": [{"type": "MA_BULL"}, {"any": [{"type": "AMPLITUDE_ABOVE", "threshold": 5.0}]}]}
    )
    assert has_amplitude_condition(nested_amp) is True
    assert has_amplitude_condition(parse_condition({"type": "MA_BULL"})) is False


def test_extract_json_and_cache_key():
    assert _extract_json('prefix```json\n{"type":"UNKNOWN"}\n```suffix') == {"type": "UNKNOWN"}
    obj = _extract_json('{"type":"UNKNOWN","mode":"explain","explain":"占位 {foo} 和 } 合法"}')
    assert "{foo}" in obj["explain"]
    assert cache_key("股价大于10元") == cache_key(" 股价大于10元 ")
    assert cache_key("a") != cache_key("b")


def test_shared_fixtures():
    base = Path(__file__).resolve().parents[4] / "proto" / "fixtures" / "conditions"
    for case in json.loads((base / "valid_query.json").read_text(encoding="utf-8"))["cases"]:
        cond = parse_condition(case["input"])
        raw = cond.model_dump_json(exclude_none=True) if isinstance(cond, UnknownResult) else to_json(cond)
        assert json.loads(raw) == case["canonical"], f"mismatch: {case['name']}"
    for case in json.loads((base / "invalid_query.json").read_text(encoding="utf-8"))["cases"]:
        with pytest.raises(ValueError):
            parse_condition(case["input"])
