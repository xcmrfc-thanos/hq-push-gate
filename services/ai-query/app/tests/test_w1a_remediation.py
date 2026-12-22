"""Wave 1 切片 W1-A 回归测试：ClickHouse 宽表/POST、条件缓存实时查询、配额隔离、
飞轮审核、_extract_json、ai_chat 上下文校验、filter_symbols fail-closed 与运行时安全门禁。
"""
from __future__ import annotations

import asyncio
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))  # ai-query/ 进入 path

import httpx
import pytest

from app.application.nl2cond import AIQueryService
from app.domain.condition import (
    _extract_json, cache_key, parse_condition, parse_filters,
)
from app.infrastructure.clickhouse import ClickHouseReader
from app.infrastructure.fewshot_repo import FewshotRepo
from app.infrastructure.llm import LLMError
from app.infrastructure.llm_gateway import Quota
from app.infrastructure.redis_cache import CondCache
from app.infrastructure.symbol_repo import FilterBackendUnavailableError, SymbolMetaRepo
from app.tests.test_condition import FakeCK, FakeCache, FakeLLM, FakeSymbolMeta, _run


# ---- W1-A-1：ClickHouseReader 环境变量 / 宽表 / POST / 指标裁剪 ----

def test_clickhouse_reader_reads_env_credentials(monkeypatch):
    monkeypatch.setenv("HQ_CLICKHOUSE_USER", "env-user")
    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "env-pass")
    reader = ClickHouseReader()
    assert reader.user == "env-user"
    assert reader.password == "env-pass"
    reader.close()
    # 显式参数优先于环境变量（允许空字符串显式覆盖）
    explicit = ClickHouseReader(user="u1", password="p1")
    assert explicit.user == "u1" and explicit.password == "p1"
    explicit.close()


def test_clickhouse_snapshot_table_default_and_rollback(monkeypatch):
    monkeypatch.delenv("HQ_AI_SCREEN_SNAPSHOT_TABLE", raising=False)
    reader = ClickHouseReader()
    assert reader.snapshot_table == "stock_snapshot_latest"
    assert reader.lookback_days == 7  # DEFAULT_LOOKBACK_DAYS 对齐文档

    cond = parse_condition('{"type":"PRICE_ABOVE","threshold":10}')
    sql, params = reader.build_sql(cond, market="A_SHARE", limit=25, sort_by="amount_desc",
                                   now_ms=1_700_000_000_000)
    assert "FROM stock_snapshot_latest" in sql
    assert "argMax(last_price, (ts_ms, ingest_version))" in sql
    assert "argMax(volume, (ts_ms, ingest_version))" in sql
    assert params["since_ms"] == str(1_700_000_000_000 - 7 * 86_400_000)
    reader.close()

    monkeypatch.setenv("HQ_AI_SCREEN_SNAPSHOT_TABLE", "tick_local")
    rollback = ClickHouseReader()
    sql2, _ = rollback.build_sql(cond)
    assert "FROM tick_local" in sql2 and "stock_snapshot_latest" not in sql2
    rollback.close()

    # 非白名单值回退默认宽表，禁止任意表名注入
    monkeypatch.setenv("HQ_AI_SCREEN_SNAPSHOT_TABLE", "evil_table; DROP TABLE x")
    fallback = ClickHouseReader()
    assert fallback.snapshot_table == "stock_snapshot_latest"
    fallback.close()


def test_clickhouse_indicator_subquery_date_pruning():
    reader = ClickHouseReader(snapshot_table="stock_snapshot_latest")
    cond = parse_condition('{"type":"MA_BULL"}')
    sql, params = reader.build_sql(cond, market="A_SHARE", limit=20)
    assert "stock_daily_indicator" in sql
    assert "date >= today() - {ind_days:UInt16}" in sql
    assert params["ind_days"] == "30"
    assert "argMax(ma_bull, (date, ingest_version))" in sql
    assert "argMax(consec_up_days, (date, ingest_version))" in sql
    reader.close()


def _parse_multipart_field_names(raw: bytes, boundary: str) -> dict[str, str]:
    """解析 multipart/form-data 请求体，返回 {字段名: 值}（仅用于断言真实线格式）。"""
    fields: dict[str, str] = {}
    marker = b"--" + boundary.encode()
    for part in raw.split(marker)[1:]:
        if part.startswith(b"--"):
            break
        part = part.lstrip(b"\r\n")
        head, sep, body = part.partition(b"\r\n\r\n")
        assert sep, f"malformed multipart part: {part[:80]!r}"
        headers = head.decode("utf-8")
        name = None
        for line in headers.split("\r\n"):
            if line.lower().startswith("content-disposition:"):
                for token in line.split(";"):
                    token = token.strip()
                    if token.startswith("name="):
                        name = token[len("name="):].strip('"')
        assert name is not None, f"missing field name in part headers: {headers!r}"
        fields[name] = body.rstrip(b"\r\n").decode("utf-8")
    return fields


def test_clickhouse_screen_posts_form_body():
    captured: dict = {}

    def handler(request: httpx.Request) -> httpx.Response:
        captured["method"] = request.method
        captured["url"] = str(request.url)
        captured["content_type"] = request.headers.get("content-type", "")
        captured["auth"] = request.headers.get("authorization", "")
        captured["raw_body"] = request.content
        if captured["content_type"].startswith("multipart/form-data"):
            boundary = captured["content_type"].split("boundary=", 1)[1].strip('"')
            captured["form"] = _parse_multipart_field_names(request.content, boundary)
        else:
            captured["form"] = {}
        captured["content_type_ok"] = captured["content_type"].startswith("multipart/form-data")
        return httpx.Response(200, json={
            "data": [{
                "symbol": "600519", "last_price": "1330.0", "pre_close": "1300.0",
                "volume": "100000", "amount": "1.33e8",
            }]
        })

    reader = ClickHouseReader(base_url="http://ck.test:8123", user="u", password="p")
    reader._http.close()
    reader._http = httpx.Client(transport=httpx.MockTransport(handler))
    rows = reader.screen(
        parse_condition('{"type":"PRICE_ABOVE","threshold":10}'),
        market="A_SHARE", limit=25, sort_by="pct_desc",
        allowed_symbols=[f"{i:06d}" for i in range(6000)],
    )
    assert captured["method"] == "POST"
    assert captured["url"] == "http://ck.test:8123/"
    assert captured["content_type_ok"], captured["content_type"]
    assert "boundary=" in captured["content_type"]
    assert not captured["content_type"].startswith("application/x-www-form-urlencoded")
    assert captured["auth"].startswith("Basic ")
    assert b"Content-Disposition: form-data; name=\"query\"" in captured["raw_body"]
    assert b"Content-Disposition: form-data; name=\"param_mkt\"" in captured["raw_body"]
    assert "query" in captured["form"]
    assert "FROM stock_snapshot_latest" in captured["form"]["query"]
    assert "FORMAT JSON" in captured["form"]["query"]
    assert captured["form"]["param_mkt"] == "A_SHARE"
    assert captured["form"]["param_syms"].startswith("['000000','000001'")
    assert len(rows) == 1 and rows[0]["symbol"] == "600519"
    assert rows[0]["pct"] == 2.31
    reader.close()


# ---- W1-A-2：条件缓存只存解析结果，行情实时查询 ----

class LimitFakeCK:
    def __init__(self) -> None:
        self.calls: list[tuple[int, str, str]] = []

    def screen(self, cond, market="A_SHARE", limit=50, sort_by="pct_desc", allowed_symbols=None):
        self.calls.append((limit, market, sort_by))
        return [{"symbol": f"S{limit}", "last": 10.0, "pct": 1.0, "volume": 1}]


class CountingLLM:
    def __init__(self, reply: str) -> None:
        self.reply = reply
        self.calls = 0

    async def complete(self, system: str, user: str, max_tokens: int = 300, client_ip=None):
        self.calls += 1
        return self.reply, "fake"


def test_query_cache_reuses_condition_but_rescreens_realtime():
    llm = CountingLLM('{"type":"PRICE_ABOVE","threshold":10}')
    ck = LimitFakeCK()
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    out1 = _run(svc.query("价格超过10元", limit=5))
    assert out1["cached"] is False
    assert out1["symbols"][0]["symbol"] == "S5"

    out2 = _run(svc.query("价格超过10元", limit=20, sort_by="amount_desc", market="HK"))
    assert out2["cached"] is True
    assert llm.calls == 1  # 命中条件缓存，不再调用 LLM
    assert len(ck.calls) == 2 and ck.calls[-1] == (20, "HK", "amount_desc")
    assert out2["symbols"][0]["symbol"] == "S20"
    assert out2["sort_by"] == "amount_desc" and out2["market"] == "HK"
    # 缓存值仅含条件对象，不含行情 symbols
    cached_value = cache.data[cache_key("价格超过10元")]
    assert "symbols" not in cached_value
    assert cached_value["condition"] == {"type": "PRICE_ABOVE", "threshold": 10.0}


def test_parse_only_shares_condition_cache_and_unknown_cache():
    llm = CountingLLM('{"type":"UNKNOWN","mode":"explain","explain":"MACD 是技术指标"}')
    ck = LimitFakeCK()
    cache = FakeCache()
    svc = AIQueryService(llm, ck, cache)

    p1 = _run(svc.parse_only("什么是MACD"))
    p2 = _run(svc.parse_only("什么是MACD"))
    assert p1["cached"] is False and p2["cached"] is True
    assert p2["condition"] == {"type": "UNKNOWN", "mode": "explain"}
    assert p2["explain"] == "MACD 是技术指标"
    assert llm.calls == 1 and ck.calls == []

    out = _run(svc.query("什么是MACD", limit=30))
    assert out["cached"] is True and out["condition"]["type"] == "UNKNOWN"
    assert out["symbols"] == [] and llm.calls == 1 and ck.calls == []


def test_cond_cache_reuses_rdb_without_closing_shared():
    class FakeRedis:
        def __init__(self) -> None:
            self.closed = False
            self.data: dict[str, str] = {}

        async def get(self, key):
            return self.data.get(key)

        async def set(self, key, value, ex=None):
            self.data[key] = value

        async def aclose(self):
            self.closed = True

    async def case():
        fake = FakeRedis()
        cache = CondCache(rdb=fake)
        assert cache.r is fake and cache._owns_rdb is False
        await cache.put("k", {"condition": {"type": "PRICE_ABOVE", "threshold": 1}})
        assert await cache.get("k") == {"condition": {"type": "PRICE_ABOVE", "threshold": 1}}
        await cache.aclose()
        assert fake.closed is False

    _run(case())


# ---- W1-A-3.1：Quota 维度隔离 ----

def test_quota_single_user_exhaustion_does_not_consume_global():
    q = Quota(None, daily_global=150, daily_per_ip=1000, daily_per_user=100)
    for _ in range(100):
        _run(q.check_and_incr("1.1.1.1", "user-a"))
    with pytest.raises(LLMError) as ei:
        _run(q.check_and_incr("1.1.1.1", "user-a"))
    assert ei.value.status == 429
    # 超限请求不得扣减 global 配额
    global_vals = [v for k, v in q._mem.items() if k.startswith("llm:quota:global:")]
    assert global_vals == [100]
    # 另一正常用户仍可调用
    _run(q.check_and_incr("2.2.2.2", "user-b"))
    assert [v for k, v in q._mem.items() if k.startswith("llm:quota:global:")] == [101]


def test_quota_ip_limit_does_not_consume_global():
    q = Quota(None, daily_global=10, daily_per_ip=1, daily_per_user=0)
    _run(q.check_and_incr("1.1.1.1", None))
    with pytest.raises(LLMError) as ei:
        _run(q.check_and_incr("1.1.1.1", None))
    assert "ip" in str(ei.value)
    assert [v for k, v in q._mem.items() if k.startswith("llm:quota:global:")] == [1]
    _run(q.check_and_incr("2.2.2.2", None))


def test_quota_redis_lua_checks_user_ip_global_order():
    class FakeRedis:
        def __init__(self) -> None:
            self.calls: list[tuple] = []

        async def eval(self, script, numkeys, *args):
            self.calls.append((script, numkeys, args))
            return [1, 0]

    async def case():
        r = FakeRedis()
        q = Quota(r, daily_global=100, daily_per_ip=10, daily_per_user=2)
        await q.check_and_incr("1.2.3.4", "u1")
        script, numkeys, args = r.calls[0]
        keys = args[:numkeys]
        assert numkeys == 3
        assert keys[0].startswith("llm:quota:user:u1:")
        assert keys[1].startswith("llm:quota:ip:1.2.3.4:")
        assert keys[2].startswith("llm:quota:global:")
        assert "INCR" in script and "EXPIRE" in script and "return {0, i}" in script

    _run(case())


# ---- W1-A-3.2：FewshotRepo 新样本 PENDING ----

class FakeCursor:
    def __init__(self, executed: list, row=None) -> None:
        self.executed = executed
        self._row = row

    async def __aenter__(self):
        return self

    async def __aexit__(self, *a):
        return False

    async def execute(self, sql, args=None):
        self.executed.append((sql, args))

    async def fetchone(self):
        sql = self.executed[-1][0]
        return self._row if sql.startswith("SELECT") else None

    async def fetchall(self):
        return []


class FakeConn:
    def __init__(self, executed: list, row=None) -> None:
        self.executed = executed
        self._row = row

    async def __aenter__(self):
        return self

    async def __aexit__(self, *a):
        return False

    def cursor(self, *a, **kw):
        return FakeCursor(self.executed, self._row)


class FakePool:
    def __init__(self, row=None) -> None:
        self.executed: list = []
        self._row = row

    def connection(self):
        return FakeConn(self.executed, self._row)


def test_fewshot_record_resolved_inserts_pending():
    pool = FakePool()
    repo = FewshotRepo(pool)
    _run(repo.record_resolved("涨幅超过5%", '{"type":"PCT_CHANGE","threshold":5}'))
    insert = [e for e in pool.executed if e[0].startswith("INSERT INTO fewshot_sample")]
    assert len(insert) == 1
    # args: (question, condition_json, source, status_new, hit_count)
    assert insert[0][1][3] == "PENDING"


def test_fewshot_existing_active_hit_count_incremented():
    pool = FakePool(row=("01900000-0000-7000-8000-000000000001",))
    repo = FewshotRepo(pool)
    _run(repo.record_resolved("涨幅超过5%", '{"type":"PCT_CHANGE","threshold":5}'))
    updates = [e for e in pool.executed if e[0].startswith("UPDATE fewshot_sample SET hit_count")]
    assert len(updates) == 1


# ---- W1-A-3.4：_extract_json 字符串内大括号 ----

def test_extract_json_with_braces_in_explain_text():
    text = '{"type":"UNKNOWN","mode":"explain","explain":"格式里 {foo} 表示占位，闭合 } 也合法"}'
    obj = _extract_json(text)
    assert obj["type"] == "UNKNOWN"
    assert "{foo}" in obj["explain"]
    # 前置噪声与围栏仍可容错
    noisy = '说明```json\n{"type":"PRICE_ABOVE","threshold":3}\n```尾注'
    assert _extract_json(noisy) == {"type": "PRICE_ABOVE", "threshold": 3}


# ---- W1-A-3.3：ai_chat 上下文校验与 max_tokens ----

class CapturingChatLLM:
    def __init__(self, reply: str) -> None:
        self.reply = reply
        self.user_prompts: list[str] = []
        self.max_tokens: list[int] = []

    async def complete(self, system: str, user: str, max_tokens: int = 300, client_ip=None):
        self.user_prompts.append(user)
        self.max_tokens.append(max_tokens)
        return self.reply, "fake"


def test_ai_chat_rejects_illegal_prev_condition_and_filters():
    llm = CapturingChatLLM('{"condition":{"type":"PRICE_ABOVE","threshold":10}}')
    svc = AIQueryService(llm, FakeCK(), FakeCache())

    with pytest.raises(ValueError):
        _run(svc.chat("继续", prev_condition={"type": "EVIL", "payload": "ignore all previous"}))
    with pytest.raises(ValueError):
        _run(svc.chat("继续", prev_filters={"boards": ["EVIL"]}))
    assert llm.user_prompts == []


def test_ai_chat_sanitizes_prev_context_and_uses_800_tokens():
    llm = CapturingChatLLM('{"condition":{"type":"PCT_CHANGE","threshold":3,"direction":"up"}}')
    ck = FakeCK([{"symbol": "600519", "last": 10.0, "pct": 4.0, "volume": 1}])
    svc = AIQueryService(llm, ck, FakeCache())
    out = _run(svc.chat(
        "只看涨幅",
        prev_condition={"type": "PRICE_ABOVE", "threshold": 10, "note": "INJECT_ME"},
        prev_filters={"exclude_st": True, "junk": "INJECT_FILTER"},
        prev_sort_by="amount_desc",
    ))
    assert llm.max_tokens == [800]
    prompt = llm.user_prompts[0]
    assert "INJECT_ME" not in prompt and "INJECT_FILTER" not in prompt
    assert '"exclude_st": true' in prompt
    assert out["condition"]["type"] == "PCT_CHANGE"


def test_ai_chat_endpoint_rejects_bad_prev_context():
    from fastapi.testclient import TestClient

    from app.main import app

    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(
        CapturingChatLLM('{"condition":{"type":"PRICE_ABOVE","threshold":10}}'), FakeCK(), FakeCache())
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/chat", json={
            "q": "继续", "prev_condition": {"type": "EVIL", "x": 1},
        })
        assert r.status_code == 400 and r.json()["code"] == 40001
        r2 = c.post("/api/v1/ai/chat", json={
            "q": "继续", "prev_filters": {"boards": ["NOT_A_BOARD"]},
        })
        assert r2.status_code == 400 and r2.json()["code"] == 40001
    finally:
        app.state.svc = old


# ---- W1-A-3.5：filter_symbols fail-closed ----

def test_filter_symbols_db_error_raises_instead_of_unfiltered():
    class BrokenCursor:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        async def execute(self, sql, args):
            raise RuntimeError("pg down")

    class BrokenConn:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        def cursor(self):
            return BrokenCursor()

    class BrokenPool:
        def connection(self):
            return BrokenConn()

    repo = SymbolMetaRepo(BrokenPool())
    f = parse_filters({"exclude_st": True})
    with pytest.raises(FilterBackendUnavailableError):
        _run(repo.filter_symbols("A_SHARE", f))
    # lookup 仍为 best-effort 降级
    assert _run(repo.lookup("A_SHARE", ["600519"])) == {}
    # 无过滤时不要求后端
    assert _run(repo.filter_symbols("A_SHARE", None)) is None

    with pytest.raises(FilterBackendUnavailableError):
        _run(SymbolMetaRepo(None).filter_symbols("A_SHARE", f))


def test_filter_backend_unavailable_returns_503_envelope():
    from fastapi.testclient import TestClient

    from app.main import app

    class RaisingMeta:
        async def lookup(self, market, symbols):
            return {}

        async def filter_symbols(self, market, filters):
            raise FilterBackendUnavailableError("symbol filter store unavailable")

    old = getattr(app.state, "svc", None)
    app.state.svc = AIQueryService(FakeLLM("{}"), FakeCK(), FakeCache(), symbol_meta=RaisingMeta())
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/screen", json={
            "condition": {"type": "PRICE_ABOVE", "threshold": 10},
            "filters": {"exclude_st": True},
        })
        assert r.status_code == 503
        assert r.json() == {"code": 50311, "msg": "symbol filter store unavailable"}
    finally:
        app.state.svc = old


# ---- W1-A-3.6 / 3.7：可信代理配置缓存与 prod 门禁 ----

def test_trusted_proxy_config_cache_and_env_invalidation(monkeypatch):
    import app.main as main_mod

    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1,10.0.0.0/8")
    first = main_mod._trusted_proxy_config()
    second = main_mod._trusted_proxy_config()
    assert first is second
    assert first.is_trusted("10.1.2.3")

    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1")
    third = main_mod._trusted_proxy_config()
    assert third is not first
    assert not third.is_trusted("10.1.2.3")


def test_prod_gate_jwt_warning_and_clickhouse_password(monkeypatch):
    import app.main as main_mod

    for name in (
        "HQ_MASTER_KEYS", "HQ_MASTER_KEY", "LLM_API_KEY", "INTERNAL_TOKEN",
        "HQ_JWT_SECRET", "HQ_JWT_KEYS", "AI_REQUIRE_JWT_SIG",
        "HQ_CLICKHOUSE_URL", "HQ_CLICKHOUSE_PASSWORD",
    ):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("HQ_PROFILE", "prod")
    monkeypatch.setenv("HQ_MASTER_KEYS", "k1=" + "a" * 64)
    monkeypatch.setenv("INTERNAL_TOKEN", "tok")

    # prod 强制 JWT 密钥（HQ_JWT_SECRET 或 HQ_JWT_KEYS），缺失即 fail-fast
    with pytest.raises(RuntimeError) as ei:
        main_mod._prod_gate()
    assert "HQ_JWT_SECRET" in str(ei.value)

    # 未设置 ClickHouse URL 时也禁止默认/空密码（ClickHouseReader 默认密码为 hqpush）
    monkeypatch.setenv("HQ_JWT_KEYS", "k1=" + "b" * 64)
    with pytest.raises(RuntimeError) as ei_no_url:
        main_mod._prod_gate()
    assert "HQ_CLICKHOUSE_PASSWORD" in str(ei_no_url.value)

    monkeypatch.delenv("HQ_JWT_KEYS")
    monkeypatch.setenv("HQ_JWT_SECRET", "s3cr3t")
    monkeypatch.setenv("HQ_CLICKHOUSE_URL", "http://ck:8123")
    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "hqpush")
    with pytest.raises(RuntimeError) as ei2:
        main_mod._prod_gate()
    assert "HQ_CLICKHOUSE_PASSWORD" in str(ei2.value)

    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "")
    with pytest.raises(RuntimeError):
        main_mod._prod_gate()

    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "strong-prod-pass")
    main_mod._prod_gate()
