"""ai-query 单测：白名单条件模型、JSON 提取容错、NL2Condition 用例编排（mock 上游）。B16-A2 async 化。"""
from __future__ import annotations

import asyncio
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))  # ai-query/ 进入 path

import pytest

from app.application.nl2cond import AIQueryService, UnknownCondition
from app.domain.condition import (
    ConditionGroup, PctChange, PriceAbove, PriceBelow, PriceRange, cache_key,
    parse_condition, to_json, _extract_json,
)
from app.infrastructure.clickhouse import _cond_fragment, _hit_reason


def _run(coro):
    return asyncio.run(coro)


# ---- 白名单条件模型 ----

def test_parse_valid_conditions():
    assert parse_condition('{"type":"PRICE_ABOVE","threshold":12.5}') == PriceAbove(threshold=12.5)
    assert parse_condition({"type": "PRICE_BELOW", "threshold": 5}) == PriceBelow(threshold=5)
    assert parse_condition('{"type":"PRICE_RANGE","low":10,"high":20}') == PriceRange(low=10, high=20)


def test_parse_rejects_outside_whitelist():
    for bad in [
        '{"type":"INDICATOR","indicator":"RSI","op":">","value":80}',  # 冻结枚举但 U0 不支持
        '{"type":"PRICE_ABOVE"}',  # 缺 threshold
        '{"type":"PRICE_ABOVE","threshold":-1}',  # 越界
        '{"type":"PRICE_RANGE","low":20,"high":10}',  # low>=high
        '{"type":"EVIL","threshold":"1; DROP TABLE tick_local"}',
        'not json at all',
        '{"type":"PRICE_ABOVE","threshold":NaN}',  # 非法数值
    ]:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_extract_json_tolerates_fences_and_prose():
    assert _extract_json('前置说明```json\n{"type":"UNKNOWN"}\n```后缀') == {"type": "UNKNOWN"}
    assert _extract_json('结果是 {"type":"PRICE_ABOVE","threshold":3.5} 请查收') == {
        "type": "PRICE_ABOVE", "threshold": 3.5,
    }


def test_cache_key_stable():
    assert cache_key("股价大于10元") == cache_key(" 股价大于10元 ")
    assert cache_key("a") != cache_key("b")


# ---- v2（ADR-042）：PCT_CHANGE 规范形 / 公共字段 / 组合树 / SQL 片段 ----

def test_pct_change_signed_normalization():
    # 负值 ≡ direction=down 别名，归一化为正幅值
    assert parse_condition('{"type":"PCT_CHANGE","threshold":-5}') == PctChange(threshold=5, direction="down")
    # 显式 direction 保留
    assert parse_condition('{"type":"PCT_CHANGE","threshold":5,"direction":"up"}') == PctChange(
        threshold=5, direction="up")
    # 未指定 direction → None（执行端默认 both），dump 省略
    assert to_json(parse_condition('{"type":"PCT_CHANGE","threshold":3}')) == '{"type":"PCT_CHANGE","threshold":3.0}'


def test_pct_change_rejects_conflicts_and_bounds():
    for bad in [
        '{"type":"PCT_CHANGE","threshold":-5,"direction":"up"}',  # 负阈值与 up 冲突
        '{"type":"PCT_CHANGE","threshold":0}',  # 零阈值
        '{"type":"PCT_CHANGE","threshold":101}',  # 越界
        '{"type":"PCT_CHANGE","threshold":5,"limit":true}',  # limit 缺 direction
        '{"type":"PCT_CHANGE","threshold":5,"limit":true,"direction":"both"}',  # Flink limit 无 both
    ]:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_overlay_fields_carried_and_dumped_only_when_set():
    cond = parse_condition(
        '{"type":"PRICE_ABOVE","threshold":12.5,"once":true,"session":"open","expire_at":1730000000000}')
    assert cond.once is True and cond.session == "open" and cond.expire_at == 1730000000000
    assert '"once":true' in to_json(cond).replace(" ", "")
    # 缺省时不出现在 JSON（兼容 v1 形态）
    plain = parse_condition('{"type":"PRICE_ABOVE","threshold":12.5}')
    assert to_json(plain) == '{"type":"PRICE_ABOVE","threshold":12.5}'


def test_group_parse_and_depth_limit():
    g = parse_condition(
        '{"all":[{"type":"PCT_CHANGE","threshold":5,"direction":"up"},'
        '{"type":"PRICE_ABOVE","threshold":10}]}')
    assert isinstance(g, ConditionGroup) and len(g.all) == 2  # type: ignore[union-attr]
    # 嵌套一层（总深度 2）合法
    nested = parse_condition(
        '{"any":[{"type":"VOLUME_ABOVE","threshold":1e6},'
        '{"all":[{"type":"PRICE_ABOVE","threshold":1},{"type":"PRICE_BELOW","threshold":2}]}]}')
    assert isinstance(nested, ConditionGroup) and nested.any is not None  # type: ignore[union-attr]
    # 深度 3 / 空组 / 双连接词 / 超 10 项 / 同时带 type → 拒绝
    depth3 = '{"all":[{"all":[{"all":[{"type":"PRICE_ABOVE","threshold":1}]}]}]}'
    for bad in [depth3, '{"all":[]}', '{"all":[],"any":[]}',
                '{"all":[' + ','.join(['{"type":"PRICE_ABOVE","threshold":1}'] * 11) + ']}',
                '{"type":"PRICE_ABOVE","threshold":1,"all":[]}']:
        with pytest.raises(ValueError):
            parse_condition(bad)


def test_sql_fragment_direction_and_unique_params():
    import itertools

    def fresh():
        return {}, itertools.count()

    params, seq = fresh()
    up = _cond_fragment(parse_condition('{"type":"PCT_CHANGE","threshold":5,"direction":"up"}'),
                        params, seq)
    assert ">= {p0:Float64}" in up and "abs(" not in up
    params, seq = fresh()
    down = _cond_fragment(parse_condition('{"type":"PCT_CHANGE","threshold":-5}'), params, seq)
    assert "<= -{p0:Float64}" in down
    # 组合树：参数名唯一（两个叶子不共用 p0），括号成对
    params, seq = fresh()
    group = _cond_fragment(parse_condition(
        '{"all":[{"type":"PRICE_ABOVE","threshold":10},{"type":"PRICE_BELOW","threshold":50}]}'),
        params, seq)
    assert group.startswith("(") and group.endswith(")") and " AND " in group
    assert sorted(k for k in params if k != "mkt") == ["p0", "p1"]


def test_hit_reason_group_joins():
    g = parse_condition(
        '{"all":[{"type":"PRICE_ABOVE","threshold":10},{"type":"PRICE_BELOW","threshold":50}]}')
    reason = _hit_reason(g, {"last": 20, "volume": 1})
    assert " AND " in reason and "last 20 > 10.0" in reason


# ---- 共享 fixture（ADR-042 单一事实源，Java/Vitest 消费同一文件） ----

def _load_fixture() -> dict:
    import json
    base = Path(__file__).resolve().parents[4] / "proto" / "fixtures" / "conditions"
    return {
        name: json.loads((base / f"{name}.json").read_text(encoding="utf-8"))["cases"]
        for name in ("valid_query", "invalid_query")
    }


def test_shared_fixture_valid_query_cases():
    import json
    from app.domain.condition import UnknownResult
    for case in _load_fixture()["valid_query"]:
        try:
            cond = parse_condition(case["input"])
            if isinstance(cond, UnknownResult):
                result = json.loads(cond.model_dump_json(exclude_none=True))
            else:
                result = json.loads(to_json(cond))
            assert result == case["canonical"], f"canonical mismatch: {case['name']}"
        except AssertionError:
            raise
        except Exception as exc:  # noqa: BLE001 合法用例任何异常都归属到具体 case
            raise AssertionError(f"valid case rejected: {case['name']} ({exc})") from exc


def test_shared_fixture_invalid_query_cases():
    for case in _load_fixture()["invalid_query"]:
        try:
            parse_condition(case["input"])
        except ValueError:
            continue
        except Exception as exc:  # noqa: BLE001 非 ValueError 的异常类型也算护栏失效
            raise AssertionError(f"wrong error type: {case['name']} ({exc!r})") from exc
        raise AssertionError(f"must reject: {case['name']}")


# ---- B26：meta 契约 + condition_version ----

def test_build_meta_contract():
    from app.api.routes import build_meta
    meta = build_meta()
    assert meta["condition_version"] == 2
    assert meta["groups"]["subscribable"] is True
    assert any(o["value"] == "pct_desc" for o in meta["sort_options"])
    types = {t["type"]: t for t in meta["query_types"]}
    assert set(types) == {
        "PRICE_ABOVE", "PRICE_BELOW", "PRICE_RANGE", "PCT_CHANGE", "VOLUME_ABOVE",
        "VOLUME_BELOW", "PCT_RANGE", "AMOUNT_ABOVE",
        "MA_BULL", "MACD_GOLDEN", "RSI_BELOW", "RSI_ABOVE", "NEW_HIGH", "CONSEC_UP",
    }
    assert len(meta["filter_options"]["boards"]) == 4
    # ADR-042 §8 / docs/14 P1：所有筛选条件均具备规则订阅映射
    assert types["VOLUME_ABOVE"]["rule_type"] == "INDICATOR"
    assert types["VOLUME_BELOW"]["rule_type"] == "INDICATOR"
    assert types["PCT_RANGE"]["rule_type"] == "INDICATOR"
    assert types["AMOUNT_ABOVE"]["rule_type"] == "INDICATOR"
    assert types["PRICE_ABOVE"]["rule_type"] == "PRICE_ABOVE"
    # 边界与 domain 常量同源
    assert types["PCT_CHANGE"]["fields"][0]["ale"] == 100.0
    assert types["PRICE_ABOVE"]["fields"][0]["le"] == 1_000_000.0


def test_query_payload_carries_condition_version():
    svc = AIQueryService(FakeLLM('{"type":"PRICE_ABOVE","threshold":100}'), FakeCK(), FakeCache())
    out = _run(svc.query("价格超过100元"))
    assert out["condition_version"] == 2


# ---- B29：条件直查端点（编排器执行口，跳过 LLM） ----

def test_screen_endpoint_condition_direct():
    from fastapi.testclient import TestClient

    from app.main import app

    ck = FakeCK([{"symbol": "600519", "last": 20.0, "pct": 1.0, "volume": 1}])
    app.state.svc = AIQueryService(FakeLLM('{"type":"UNKNOWN"}'), ck, FakeCache())
    c = TestClient(app)

    r = c.post("/api/v1/ai/screen", json={"condition": {"type": "PRICE_ABOVE", "threshold": 1}, "limit": 10})
    assert r.status_code == 200
    d = r.json()["data"]
    assert d["condition_version"] == 2 and d["symbols"][0]["symbol"] == "600519"

    g = c.post("/api/v1/ai/screen", json={
        "condition": {"all": [{"type": "PRICE_ABOVE", "threshold": 1},
                              {"type": "PRICE_BELOW", "threshold": 50}]}})
    assert g.status_code == 200 and ck.last_cond is not None

    bad = c.post("/api/v1/ai/screen", json={"condition": {"type": "UNKNOWN"}})
    assert bad.status_code == 422


# ---- 用例编排（mock 上游） ----

class FakeLLM:
    def __init__(self, reply: str) -> None:
        self.reply = reply
        self.prompts: list[str] = []

    async def complete(self, system: str, user: str, max_tokens: int = 300, client_ip: str | None = None):
        self.prompts.append(user)
        return self.reply, "fake"


class FakeCK:
    def __init__(self, rows: list[dict] | None = None) -> None:
        self.rows = rows or []
        self.last_cond = None
        self.last_market = None
        self.last_sort_by = None
        self.calls = 0

    def screen(self, cond, market="A_SHARE", limit=50, sort_by="pct_desc", allowed_symbols=None):
        self.calls += 1
        self.last_cond = cond
        self.last_market = market
        self.last_sort_by = sort_by
        self.last_allowed = allowed_symbols
        return self.rows


class FakeSymbolMeta:
    def __init__(self, mapping: dict[str, dict[str, str]], filtered: list[str] | None = None) -> None:
        self.mapping = mapping
        self.filtered = filtered

    async def lookup(self, market: str, symbols: list[str]) -> dict[str, dict[str, str]]:
        return {s: self.mapping[s] for s in symbols if s in self.mapping}

    async def filter_symbols(self, market: str, filters) -> list[str] | None:
        return self.filtered


class FakeCache:
    def __init__(self) -> None:
        self.data: dict = {}

    async def get(self, key):
        return self.data.get(key)

    async def put(self, key, payload):
        self.data[key] = payload


def test_query_happy_path_and_cache():
    llm = FakeLLM('{"type":"PRICE_ABOVE","threshold":100}')
    ck = FakeCK([{"symbol": "600519", "last": 1330.0, "pct": 2.4, "volume": 1e6}])
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    out = _run(svc.query("价格超过100元的股票", 10))
    assert out["cached"] is False
    assert out["condition"]["type"] == "PRICE_ABOVE"
    assert out["symbols"][0]["symbol"] == "600519"
    # 二次同问命中条件缓存，不再调用 LLM；行情仍实时重查 CK
    out2 = _run(svc.query("价格超过100元的股票", 10))
    assert out2["cached"] is True and out2["symbols"] == out["symbols"]
    assert len(llm.prompts) == 1


def test_query_unknown_condition_returns_explain():
    """UNKNOWN mode=explain → HTTP 200 code=0，不再 raise UnknownCondition。"""
    svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"MACD是技术指标"}'), FakeCK(), FakeCache()
    )
    out = _run(svc.query("什么是MACD"))
    assert out["condition"]["type"] == "UNKNOWN"
    assert out["condition"]["mode"] == "explain"
    assert out["explain"] == "MACD是技术指标"
    assert out["symbols"] == []


def test_query_unknown_unsupported_still_200():
    """UNKNOWN mode=unsupported → 200，explain 携带说明。"""
    svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不支持基本面筛选"}'), FakeCK(), FakeCache()
    )
    out = _run(svc.query("优质白马股"))
    assert out["condition"]["mode"] == "unsupported"
    assert "不支持" in (out["explain"] or "")


def test_query_unknown_condition_maps_to_error():
    """parse 阶段 ValueError（格式错误）仍然抛 UnknownCondition。"""
    svc = AIQueryService(FakeLLM('not valid json at all'), FakeCK(), FakeCache())
    with pytest.raises(UnknownCondition):
        _run(svc.query("今天天气怎么样"))


def test_query_strips_injection_suffix_and_keeps_whitelisted_cond():
    # LLM 被诱导附加 SQL 注入后缀 → 仅提取首个 JSON 对象；数值为纯 float，不携带注入载荷
    ck = FakeCK()
    svc = AIQueryService(
        FakeLLM('{"type":"PRICE_ABOVE","threshold":1} UNION SELECT 1 --'),
        ck, FakeCache(),
    )
    out = _run(svc.query("anything"))
    assert ck.last_cond.threshold == 1.0  # type: ignore[union-attr]
    assert out["condition"] == {"type": "PRICE_ABOVE", "threshold": 1.0}


def test_to_json_roundtrip():
    assert to_json(PriceAbove(threshold=12.5)) == '{"type":"PRICE_ABOVE","threshold":12.5}'


def test_parse_endpoint_skips_ck_and_supports_explain():
    from fastapi.testclient import TestClient

    from app.main import app

    ck = FakeCK([{"symbol": "600519", "last": 20.0, "pct": 1.0, "volume": 1}])
    app.state.svc = AIQueryService(FakeLLM('{"type":"AMOUNT_ABOVE","threshold":100000000}'), ck, FakeCache())
    c = TestClient(app)

    r = c.post("/api/v1/ai/parse", json={"q": "成交额超过1亿"})
    assert r.status_code == 200
    d = r.json()["data"]
    assert d["condition"] == {"type": "AMOUNT_ABOVE", "threshold": 100000000.0}
    assert ck.calls == 0

    app.state.svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"explain","explain":"MACD是均线指标"}'), ck, FakeCache()
    )
    r2 = c.post("/api/v1/ai/parse", json={"q": "什么是MACD"})
    assert r2.status_code == 200
    d2 = r2.json()["data"]
    assert d2["condition"] == {"type": "UNKNOWN", "mode": "explain"}
    assert d2["explain"] == "MACD是均线指标"
    assert ck.calls == 0


def test_screen_enriches_symbol_meta_and_sort_by():
    from fastapi.testclient import TestClient

    from app.main import app

    ck = FakeCK([{"symbol": "600519", "last": 1500.0, "pct": 3.2, "volume": 10000, "amount": 1.5e9,
                  "hit_reason": "amount 1500000000 > 100000000"}])
    meta_repo = FakeSymbolMeta({"600519": {"name": "贵州茅台", "board": "主板"}})
    app.state.svc = AIQueryService(FakeLLM("{}"), ck, FakeCache(), symbol_meta=meta_repo)
    c = TestClient(app)

    r = c.post("/api/v1/ai/screen", json={
        "condition": {"type": "AMOUNT_ABOVE", "threshold": 1e8},
        "market": "A_SHARE",
        "sort_by": "amount_desc",
        "limit": 20,
    })
    assert r.status_code == 200
    d = r.json()["data"]
    assert d["sort_by"] == "amount_desc"
    assert ck.last_sort_by == "amount_desc"
    assert d["symbols"][0]["name"] == "贵州茅台"
    assert d["symbols"][0]["board"] == "主板"
    assert "hit_reason" in d["symbols"][0]

    bad_sort = c.post("/api/v1/ai/screen", json={
        "condition": {"type": "PRICE_ABOVE", "threshold": 10},
        "sort_by": "evil; DROP TABLE tick_local",
    })
    assert bad_sort.status_code == 400 and bad_sort.json()["code"] == 40001


def test_validation_error_uses_unified_envelope():
    """FastAPI 参数校验失败统一收口为 {code: 40001, msg} + HTTP 400（docs/11 §2.2）。"""
    from fastapi.testclient import TestClient

    from app.main import app

    c = TestClient(app)
    r = c.post("/api/v1/ai/query", json={"q": ""})
    assert r.status_code == 400
    body = r.json()
    assert body["code"] == 40001 and "msg" in body


def test_clickhouse_build_sql_lookback_and_sort_whitelist():
    from app.infrastructure.clickhouse import ClickHouseReader

    reader = ClickHouseReader(base_url="http://127.0.0.1:23004", lookback_days=7)
    sql, params = reader.build_sql(
        parse_condition('{"type":"PRICE_ABOVE","threshold":10}'),
        market="A_SHARE", limit=25, sort_by="amount_desc", now_ms=1_700_000_000_000,
    )
    assert "ts_ms >= {since_ms:Int64}" in sql
    assert "ORDER BY amount DESC, last_price DESC" in sql
    assert params["since_ms"] == str(1_700_000_000_000 - 7 * 86_400_000)

    with pytest.raises(ValueError):
        reader.build_sql(parse_condition('{"type":"PRICE_ABOVE","threshold":10}'), sort_by="bad")
    with pytest.raises(ValueError):
        reader.build_sql(parse_condition('{"type":"PRICE_ABOVE","threshold":10}'), market="INVALID")
