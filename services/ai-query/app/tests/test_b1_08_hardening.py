"""B1-08 加固回归：LLM 故障转移、配额内存清理、条件/SQL 边界、JWT 吊销与 prod 门禁。"""
from __future__ import annotations

import asyncio
import base64
import hashlib
import hmac
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))  # ai-query/ 进入 path

import httpx
import pytest

from app.domain.condition import (
    ConditionShapeError, ScreenFilters, UnknownResult, parse_condition,
)
from app.infrastructure.clickhouse import _hit_reason
from app.infrastructure.llm import Channel, LLMError, complete_once
from app.infrastructure.llm_gateway import ChannelState, GatewayConfig, LLMGateway, Quota
from app.infrastructure.symbol_repo import SymbolMetaRepo, _escape_like
from app.infrastructure.trusted_proxy import (
    TrustedProxyConfig, identity_revoked, parse_jwt_claims, parse_jwt_uid,
    resolve_identity, resolve_user_id,
)


def _run(coro):
    return asyncio.run(coro)


def _ch(db_id: int, host: str) -> Channel:
    return Channel(model_db_id=str(db_id), name=f"ch{db_id}", base_url=f"https://{host}",
                   api_key="k", model_id="m", weight=1)


def _ok(content: str = '{"type":"UNKNOWN"}') -> httpx.Response:
    return httpx.Response(200, json={"choices": [{"message": {"content": content}}]})


class FakeRepo:
    def __init__(self, channels: list[Channel]) -> None:
        self.channels = channels

    async def list_channels(self, model_type: str = "chat") -> list[Channel]:
        return list(self.channels)


def _gw(channels: list[Channel], handler) -> LLMGateway:
    http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    return LLMGateway(FakeRepo(channels), http, ChannelState(None), Quota(None, 0, 0), GatewayConfig())


# ---- 1. complete_once 统一封装 LLMError，触发熔断/故障转移 ----

def test_complete_once_wraps_transport_error_as_llm_error():
    async def case():
        async def handler(request: httpx.Request) -> httpx.Response:
            raise httpx.ConnectError("connection refused", request=request)
        http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        with pytest.raises(LLMError):
            await complete_once(http, _ch(1, "a.test"), "sys", "user")
    _run(case())


def test_gateway_fails_over_on_transport_and_bad_json():
    async def case():
        async def handler(request: httpx.Request) -> httpx.Response:
            if request.url.host == "a.test":
                raise httpx.ReadTimeout("timeout", request=request)
            return _ok()
        gw = _gw([_ch(1, "a.test"), _ch(2, "b.test")], handler)
        text, name = await gw.complete("sys", "user")
        assert text.startswith("{") and name == "ch2"
        assert await gw._state.fail_count_incr(1) == 2  # 已计 1，本断言再 +1

        async def bad_json(request: httpx.Request) -> httpx.Response:
            if request.url.host == "a.test":
                return httpx.Response(200, content=b"not-json", headers={"content-type": "application/json"})
            return _ok()
        gw2 = _gw([_ch(1, "a.test"), _ch(2, "b.test")], bad_json)
        _, name2 = await gw2.complete("sys", "user")
        assert name2 == "ch2"
        assert await gw2._state.fail_count_incr(1) == 2
    _run(case())


# ---- 2. Quota._mem 历史日期清理与条目上限 ----

def test_quota_mem_prunes_old_dates_on_date_switch():
    q = Quota(None, daily_global=10, daily_per_ip=0, daily_per_user=0)
    q._mem["llm:quota:global:19990101"] = 5
    q._mem["llm:quota:ip:1.1.1.1:19990101"] = 2
    _run(q.check_and_incr("2.2.2.2", None))
    assert all(not k.endswith(":19990101") for k in q._mem)
    assert len(q._mem) == 1


def test_quota_mem_caps_entries_prevent_oom():
    q = Quota(None, daily_global=0, daily_per_ip=0, daily_per_user=100,
              max_mem_entries=5)
    for i in range(12):
        _run(q.check_and_incr(None, f"user-{i}"))
    assert len(q._mem) <= 5


# ---- 3. condition / symbol_repo / clickhouse 边界 ----

def test_unknown_result_explain_is_truncated():
    cond = parse_condition({"type": "UNKNOWN", "mode": "explain", "explain": "x" * 1000})
    assert isinstance(cond, UnknownResult)
    assert len(cond.explain or "") == 500


def test_group_non_dict_item_raises_shape_error_not_type_error():
    with pytest.raises(ConditionShapeError):
        parse_condition({"all": [123]})
    with pytest.raises(ValueError):
        parse_condition({"any": [{"type": "PRICE_ABOVE", "threshold": 1}, None]})


def test_screen_endpoint_malformed_group_returns_400():
    from fastapi.testclient import TestClient

    from app.main import app
    from app.tests.test_condition import FakeCK, FakeCache, FakeLLM

    old = getattr(app.state, "svc", None)
    app.state.svc = __import__("app.application.nl2cond", fromlist=["AIQueryService"]).AIQueryService(
        FakeLLM("{}"), FakeCK(), FakeCache())
    try:
        c = TestClient(app)
        r = c.post("/api/v1/ai/screen", json={"condition": {"all": [123]}})
        assert r.status_code == 400 and r.json()["code"] == 40001
    finally:
        app.state.svc = old


def test_symbol_repo_escapes_ilike_wildcards():
    executed: list[tuple[str, tuple]] = []

    class FakeCursor:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        async def execute(self, sql, args):
            executed.append((sql, tuple(args)))

        async def fetchall(self):
            return []

    class FakeConn:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *a):
            return False

        def cursor(self):
            return FakeCursor()

    class FakePool:
        def connection(self):
            return FakeConn()

    assert _escape_like("50%_\\x") == "50\\%\\_\\\\x"
    repo = SymbolMetaRepo(FakePool())
    f = ScreenFilters(industries=["50%_\\x"], concepts=["a_b%"])
    _run(repo.filter_symbols("A_SHARE", f))
    sql, args = executed[0]
    assert "ESCAPE" in sql
    assert "%50\\%\\_\\\\x%" in args
    assert "%a\\_b\\%%" in args


def test_hit_reason_pct_change_none_direction_uses_abs():
    cond = parse_condition({"type": "PCT_CHANGE", "threshold": 3})
    assert _hit_reason(cond, {"last": 10}) == "abs(pct) >= 3.0%"
    up = parse_condition({"type": "PCT_CHANGE", "threshold": 3, "direction": "up"})
    assert _hit_reason(up, {"last": 10}) == "pct >= 3.0%"
    down = parse_condition({"type": "PCT_CHANGE", "threshold": 3, "direction": "down"})
    assert _hit_reason(down, {"last": 10}) == "pct <= -3.0%"


# ---- 4. JWT typ 严格校验与吊销/注销拦截 ----

def _b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _jwt(payload: dict, secret: str | None = None) -> str:
    header = _b64url(json.dumps({"alg": "HS256", "typ": "JWT"}, separators=(",", ":")).encode())
    body = _b64url(json.dumps(payload, separators=(",", ":")).encode())
    signing = f"{header}.{body}".encode("ascii")
    sig = hmac.new(secret.encode(), signing, hashlib.sha256).digest() if secret else b""
    return f"{header}.{body}.{_b64url(sig)}"


def test_jwt_requires_explicit_access_typ_and_extracts_jti(monkeypatch):
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    cfg = TrustedProxyConfig.from_env("127.0.0.1")
    missing_typ = _jwt({"uid": "u1", "jti": "j1"})
    assert parse_jwt_uid(missing_typ) is None
    assert resolve_user_id({"Authorization": f"Bearer {missing_typ}"}, "127.0.0.1", cfg) is None
    access = _jwt({"uid": "u1", "typ": "access", "jti": "j1"})
    claims = parse_jwt_claims(access)
    assert claims is not None and claims.uid == "u1" and claims.jti == "j1"
    ident = resolve_identity({"Authorization": f"Bearer {access}"}, "127.0.0.1", cfg)
    assert ident.uid == "u1" and ident.jti == "j1"

    # APISIX 同时注入 X-User-Id 与透传 Authorization 时，应一并提取匹配的 jti 供吊销检查
    ident_with_hdr = resolve_identity(
        {"X-User-Id": "u1", "Authorization": f"Bearer {access}"}, "127.0.0.1", cfg
    )
    assert ident_with_hdr.uid == "u1" and ident_with_hdr.jti == "j1"

    # JWT uid 与 X-User-Id 不一致时不采纳 JWT 的 jti
    ident_mismatch = resolve_identity(
        {"X-User-Id": "u2", "Authorization": f"Bearer {access}"}, "127.0.0.1", cfg
    )
    assert ident_mismatch.uid == "u2" and ident_mismatch.jti is None


def test_identity_revoked_checks_jti_and_deleted_uid():
    class FakeRdb:
        def __init__(self, keys: set[str]) -> None:
            self.keys = keys

        async def exists(self, key: str) -> int:
            return 1 if key in self.keys else 0

    assert _run(identity_revoked(FakeRdb({"revoke:access:j1"}), "u1", "j1")) is True
    assert _run(identity_revoked(FakeRdb({"auth:deleted:u1"}), "u1", "j1")) is True
    assert _run(identity_revoked(FakeRdb(set()), "u1", "j1")) is False
    assert _run(identity_revoked(None, "u1", "j1")) is False


def test_middleware_rejects_revoked_or_deleted_identity_with_401(monkeypatch):
    from fastapi.testclient import TestClient

    from app.main import app
    from app.tests.test_runtime_observability import RecorderSvc

    class FakeRdb:
        def __init__(self, keys: set[str]) -> None:
            self.keys = keys

        async def exists(self, key: str) -> int:
            return 1 if key in self.keys else 0

    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "testclient")
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    old_svc = getattr(app.state, "svc", None)
    old_rdb = getattr(app.state, "rdb", None)
    try:
        app.state.svc = RecorderSvc()
        token = _jwt({"uid": "u1", "typ": "access", "jti": "j1"})
        headers = {"Authorization": f"Bearer {token}"}
        client = TestClient(app)

        app.state.rdb = FakeRdb({"revoke:access:j1"})
        r1 = client.post("/api/v1/ai/query", json={"q": "股价大于1元"}, headers=headers)
        assert r1.status_code == 401
        # APISIX 同时传 X-User-Id + Authorization 时同样命中 revoke:access:{jti}
        r1_apisix = client.post(
            "/api/v1/ai/query",
            json={"q": "股价大于1元"},
            headers={"X-User-Id": "u1", **headers},
        )
        assert r1_apisix.status_code == 401

        app.state.rdb = FakeRdb({"auth:deleted:u1"})
        r2 = client.post("/api/v1/ai/query", json={"q": "股价大于1元"}, headers=headers)
        assert r2.status_code == 401

        app.state.rdb = FakeRdb(set())
        r3 = client.post("/api/v1/ai/query", json={"q": "股价大于1元"}, headers=headers)
        assert r3.status_code == 200
    finally:
        app.state.svc = old_svc
        app.state.rdb = old_rdb
