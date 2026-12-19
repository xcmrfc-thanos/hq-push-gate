"""运行时加固单测：JSON 日志/span/trace 传播、可信代理 XFF 与用户身份、每用户 LLM 日配额。"""
from __future__ import annotations

import asyncio
import base64
import hashlib
import hmac
import json
import logging
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))  # ai-query/ 进入 path

import httpx
import pytest
from fastapi.testclient import TestClient

from app.infrastructure.llm import Channel, LLMError
from app.infrastructure.llm_gateway import ChannelState, GatewayConfig, LLMGateway, Quota
from app.infrastructure.logging_setup import JsonFormatter
from app.infrastructure.tracing import (
    SpanLink,
    current_client_ip,
    current_user_id,
    format_traceparent,
    normalize_trace_id,
    parse_traceparent,
    start_span,
    user_ip_scope,
)
from app.infrastructure.trusted_proxy import (
    TrustedProxyConfig,
    parse_jwt_uid,
    resolve_client_ip,
    resolve_user_id,
)
from app.main import app


def _run(coro):
    return asyncio.run(coro)


class RecorderSvc:
    def __init__(self) -> None:
        self.seen: dict = {}

    async def query(self, question, limit=50, client_ip=None, market="A_SHARE", sort_by="pct_desc", **_kw):
        self.seen = {
            "client_ip": client_ip,
            "ctx_ip": current_client_ip(),
            "ctx_uid": current_user_id(),
            "question": question,
        }
        return {
            "condition": {"type": "PRICE_ABOVE", "threshold": 1},
            "symbols": [],
            "sort_by": sort_by,
            "market": market,
            "condition_version": 2,
        }


def _b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def _make_jwt(payload: dict, secret: str | None = None, alg: str = "HS256") -> str:
    header = _b64url(json.dumps({"alg": alg, "typ": "JWT"}, separators=(",", ":")).encode())
    body = _b64url(json.dumps(payload, separators=(",", ":")).encode())
    signing = f"{header}.{body}".encode("ascii")
    if secret is None:
        sig = b""
    else:
        sig = hmac.new(secret.encode("utf-8"), signing, hashlib.sha256).digest()
    return f"{header}.{body}.{_b64url(sig)}"


def test_json_formatter_emits_trace_and_span_context():
    fmt = JsonFormatter()
    record = logging.LogRecord("ai-query", logging.INFO, __file__, 1, "hello %s", ("world",), None)
    record.event_id = "evt-1"
    with start_span("unit.span", trace_id="abcdef1234567890", attributes={"k": "v"}) as span:
        line = fmt.format(record)
        data = json.loads(line)
        assert data["service"] == "ai-query"
        assert data["level"] == "INFO"
        assert data["msg"] == "hello world"
        assert data["trace_id"] == "abcdef1234567890"
        assert data["span_id"] == span.span_id
        assert data["event_id"] == "evt-1"


def test_span_links_and_finish_event():
    with start_span("root", trace_id="aaaa111122223333") as root:
        pass
    with start_span(
        "batch.child", trace_id="bbbb444455556666",
        links=[SpanLink.from_span(root, relation="async_batch")],
        attributes={"batch.size": 10},
    ) as child:
        pass
    ev = child.as_dict()
    assert ev["event"] == "span"
    assert ev["name"] == "batch.child"
    assert ev["status"] == "ok"
    assert ev["parent_span_id"] == ""
    assert ev["links"][0]["trace_id"] == "aaaa111122223333"
    assert ev["links"][0]["span_id"] == root.span_id
    assert ev["links"][0]["attributes"] == {"relation": "async_batch"}
    assert ev["attributes"]["batch.size"] == 10

    with pytest.raises(RuntimeError):
        with start_span("failing", trace_id="cccc") as bad:
            raise RuntimeError("boom")
    assert bad.as_dict()["status"] == "error"


def test_traceparent_parse_and_format():
    tp = format_traceparent("abc123", "1234567890abcdef")
    assert tp == "00-00000000000000000000000000abc123-1234567890abcdef-01"
    assert parse_traceparent(tp) == ("00000000000000000000000000abc123", "1234567890abcdef")
    assert parse_traceparent("bad") is None
    assert normalize_trace_id("ABC123") == "00000000000000000000000000abc123"


def test_trace_middleware_echoes_headers():
    client = TestClient(app)
    r = client.get("/healthz", headers={"X-Trace-Id": "trace-abc", "traceparent": format_traceparent("feed", "0011223344556677")})
    assert r.status_code == 200
    assert r.headers["X-Trace-Id"] == "trace-abc"
    parts = r.headers["traceparent"].split("-")
    assert len(parts) == 4 and parts[0] == "00" and len(parts[1]) == 32 and len(parts[2]) == 16
    assert parts[1] == normalize_trace_id("trace-abc")


def test_trusted_proxy_xff_resolution():
    cfg = TrustedProxyConfig.from_env("127.0.0.1,::1,10.0.0.0/8, proxy.internal ")
    # 可信代理链：从右往左剥离可信代理，取最右不可信地址（防伪造首个 XFF）
    assert resolve_client_ip("127.0.0.1", "1.2.3.4, 198.51.100.9, 10.1.2.3, 127.0.0.1", cfg) == "198.51.100.9"
    assert resolve_client_ip("10.2.3.4", "203.0.113.8, 10.1.1.1", cfg) == "203.0.113.8"
    # 非可信直连对端：完全忽略 XFF
    assert resolve_client_ip("203.0.113.50", "1.2.3.4", cfg) == "203.0.113.50"
    # 可信对端无 XFF / 畸形 XFF：回退到最右有效地址
    assert resolve_client_ip("127.0.0.1", "", cfg) == "127.0.0.1"
    assert resolve_client_ip("127.0.0.1", "garbage", cfg) == "127.0.0.1"
    # 主机名形式的可信代理
    assert resolve_client_ip("proxy.internal", "198.51.100.7", cfg) == "198.51.100.7"


def test_trusted_user_identity_header_and_jwt(monkeypatch):
    cfg = TrustedProxyConfig.from_env("127.0.0.1,testclient")
    assert resolve_user_id({"X-User-Id": "01900000-0000-7000-8000-000000000001"}, "127.0.0.1", cfg) == (
        "01900000-0000-7000-8000-000000000001")
    assert resolve_user_id({"X-User-Id": "user-1;drop"}, "127.0.0.1", cfg) is None
    # 非可信直连对端伪造身份头一律忽略
    assert resolve_user_id({"X-User-Id": "attacker"}, "203.0.113.9", cfg) is None

    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    token = _make_jwt({"uid": "u-jwt", "typ": "access"})
    assert resolve_user_id({"Authorization": f"Bearer {token}"}, "127.0.0.1", cfg) == "u-jwt"
    # refresh token 不可当 access 使用
    refresh = _make_jwt({"uid": "u-jwt", "typ": "refresh"})
    assert resolve_user_id({"Authorization": f"Bearer {refresh}"}, "127.0.0.1", cfg) is None

    monkeypatch.setenv("HQ_JWT_SECRET", "s3cr3t")
    signed = _make_jwt({"uid": "u-signed", "typ": "access", "exp": 9999999999}, secret="s3cr3t")
    assert parse_jwt_uid(signed, b"s3cr3t") == "u-signed"
    assert parse_jwt_uid(signed, b"wrong-secret") is None
    expired = _make_jwt({"uid": "u-exp", "typ": "access", "exp": 1}, secret="s3cr3t")
    assert parse_jwt_uid(expired, b"s3cr3t", now=100) is None
    tampered = signed[:-2] + ("AA" if not signed.endswith("AA") else "BB")
    assert parse_jwt_uid(tampered, b"s3cr3t") is None
    assert resolve_user_id({"Authorization": f"Bearer {signed}"}, "127.0.0.1", cfg) == "u-signed"
    # 签名错误且配置密钥：拒绝
    assert resolve_user_id({"Authorization": f"Bearer {_make_jwt({'uid': 'evil'}, secret='other')}"}, "127.0.0.1", cfg) is None


def test_route_uses_trusted_xff_and_uid_context(monkeypatch):
    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "testclient,10.0.0.0/8")
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    svc = RecorderSvc()
    old = getattr(app.state, "svc", None)
    app.state.svc = svc
    try:
        client = TestClient(app)
        resp = client.post(
            "/api/v1/ai/query",
            json={"q": "股价大于1元"},
            headers={
                "X-Forwarded-For": "1.2.3.4, 198.51.100.9, 10.1.2.3",
                "X-User-Id": "01900000-0000-7000-8000-000000000042",
                "X-Trace-Id": "trace-route",
            },
        )
        assert resp.status_code == 200
        assert resp.headers["X-Trace-Id"] == "trace-route"
        # 1.2.3.4 为可伪造首个值被忽略；从右剥离可信代理后得到 198.51.100.9
        assert svc.seen["client_ip"] == "198.51.100.9"
        assert svc.seen["ctx_uid"] == "01900000-0000-7000-8000-000000000042"
    finally:
        app.state.svc = old


def test_route_ignores_xff_from_untrusted_peer(monkeypatch):
    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1")
    svc = RecorderSvc()
    old = getattr(app.state, "svc", None)
    app.state.svc = svc
    try:
        client = TestClient(app)
        resp = client.post(
            "/api/v1/ai/query",
            json={"q": "股价大于1元"},
            headers={"X-Forwarded-For": "1.2.3.4", "X-User-Id": "spoofed"},
        )
        assert resp.status_code == 200
        assert svc.seen["client_ip"] != "1.2.3.4"
        assert svc.seen["ctx_uid"] == ""
    finally:
        app.state.svc = old


def test_per_user_daily_quota():
    async def case():
        q = Quota(None, daily_global=0, daily_per_ip=0, daily_per_user=1)
        await q.check_and_incr("1.1.1.1", "user-a")
        with pytest.raises(LLMError) as ei:
            await q.check_and_incr("2.2.2.2", "user-a")  # 换 IP 仍受用户日额度约束
        assert ei.value.status == 429 and ei.value.retry_after > 0
        await q.check_and_incr("1.1.1.1", "user-b")  # 其他用户不受影响
        await q.check_and_incr("1.1.1.1", None)  # 无身份不触发用户额度
    _run(case())


def _ch() -> Channel:
    return Channel(model_db_id="1", name="ch1", base_url="https://up.test", api_key="k", model_id="m", weight=1)


class _Repo:
    async def list_channels(self, model_type: str = "chat") -> list[Channel]:
        return [_ch()]


def test_gateway_uses_context_identity_and_propagates_trace(monkeypatch):
    async def case():
        captured: dict = {}

        async def handler(request: httpx.Request) -> httpx.Response:
            captured["headers"] = dict(request.headers)
            return httpx.Response(200, json={"choices": [{"message": {"content": "ok"}}]})
        http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        gw = LLMGateway(_Repo(), http, ChannelState(None),
                        Quota(None, daily_global=0, daily_per_ip=0, daily_per_user=1), GatewayConfig())
        with user_ip_scope("user-1", "203.0.113.7"):
            with start_span("request", trace_id="abc123"):
                text, name = await gw.complete("sys", "user")
                assert text == "ok" and name == "ch1"
                hdrs = captured["headers"]
                assert hdrs.get("x-trace-id") == "abc123"
                assert hdrs.get("traceparent", "").startswith("00-" + normalize_trace_id("abc123") + "-")
            with pytest.raises(LLMError) as ei:
                await gw.complete("sys", "user")
            assert ei.value.status == 429
        with user_ip_scope("user-2", "203.0.113.8"):
            await gw.complete("sys", "user")
    _run(case())
