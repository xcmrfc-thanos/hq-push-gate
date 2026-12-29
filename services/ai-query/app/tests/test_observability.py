"""Unit tests for JSON logging, pure W3C traceparent, trusted proxy, JWT keyring, and prod gate."""
from __future__ import annotations

import json
import logging

import pytest
from fastapi.testclient import TestClient

import app.main as main_mod
from app.infrastructure.logging_setup import JsonFormatter
from app.infrastructure.tracing import (
    SpanLink,
    current_client_ip,
    current_user_id,
    format_traceparent,
    normalize_trace_id,
    parse_traceparent,
    start_span,
)
from app.infrastructure.trusted_proxy import (
    TrustedProxyConfig,
    identity_revoked,
    parse_jwt_claims,
    parse_jwt_keyring,
    parse_jwt_uid,
    resolve_client_ip,
    resolve_identity,
    resolve_user_id,
)
from app.tests.conftest import FakeRedis, make_jwt, run


class RecorderSvc:
    def __init__(self) -> None:
        self.seen: dict = {}

    async def query(self, question, limit=50, client_ip=None, market="A_SHARE", sort_by="pct_desc", **_kw):
        self.seen = {"client_ip": client_ip, "ctx_ip": current_client_ip(), "ctx_uid": current_user_id()}
        return {"condition": {"type": "PRICE_ABOVE", "threshold": 1}, "symbols": [], "condition_version": 2}


def test_json_formatter_and_span_links():
    fmt = JsonFormatter()
    rec = logging.LogRecord("ai-query", logging.INFO, __file__, 1, "hello %s", ("world",), None)
    with start_span("unit.span", trace_id="abcdef1234567890") as span:
        data = json.loads(fmt.format(rec))
        assert data["trace_id"] == "abcdef1234567890" and data["span_id"] == span.span_id
    with start_span("child", links=[SpanLink.from_span(span, relation="batch")]) as child:
        pass
    assert child.as_dict()["links"][0]["span_id"] == span.span_id


def test_traceparent_pure_middleware_and_500_header(monkeypatch):
    tp = format_traceparent("abc123", "1234567890abcdef")
    assert parse_traceparent(tp) == (normalize_trace_id("abc123"), "1234567890abcdef")
    assert parse_traceparent("bad") is None

    c = TestClient(main_mod.app)
    r = c.get("/healthz", headers={"traceparent": tp})
    assert r.status_code == 200
    assert "x-trace-id" not in {k.lower() for k in r.headers}
    assert r.headers["traceparent"].split("-")[1] == normalize_trace_id("abc123")

    # Unhandled exception in downstream route must still return traceparent + 50000 envelope
    async def boom():
        raise RuntimeError("boom")

    route = main_mod.app.add_api_route("/_test_boom", boom)
    try:
        r500 = c.get("/_test_boom", headers={"traceparent": tp})
        assert r500.status_code == 500 and r500.json()["code"] == 50000
        assert r500.headers["traceparent"].split("-")[1] == normalize_trace_id("abc123")
    finally:
        main_mod.app.router.routes.remove(route) if route in main_mod.app.router.routes else None


def test_trusted_proxy_xff_resolution_and_cache(monkeypatch):
    cfg = TrustedProxyConfig.from_env("127.0.0.1,::1,10.0.0.0/8, proxy.internal ")
    assert resolve_client_ip("127.0.0.1", "1.2.3.4, 198.51.100.9, 10.1.2.3, 127.0.0.1", cfg) == "198.51.100.9"
    assert resolve_client_ip("203.0.113.50", "1.2.3.4", cfg) == "203.0.113.50"
    assert resolve_client_ip("127.0.0.1", "garbage", cfg) == "127.0.0.1"
    assert resolve_client_ip("proxy.internal", "198.51.100.7", cfg) == "198.51.100.7"

    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1,10.0.0.0/8")
    first = main_mod._trusted_proxy_config()
    assert main_mod._trusted_proxy_config() is first and first.is_trusted("10.1.2.3")
    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1")
    third = main_mod._trusted_proxy_config()
    assert third is not first and not third.is_trusted("10.1.2.3")


def test_route_trusted_xff_and_revocation_middleware(monkeypatch):
    monkeypatch.setenv("HQ_TRUSTED_PROXIES", "testclient,10.0.0.0/8")
    monkeypatch.setenv("HQ_PROFILE", "dev")
    monkeypatch.delenv("HQ_JWT_KEYS", raising=False)
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    svc = RecorderSvc()
    old_svc = getattr(main_mod.app.state, "svc", None)
    old_rdb = getattr(main_mod.app.state, "rdb", None)
    try:
        main_mod.app.state.svc = svc
        c = TestClient(main_mod.app)
        resp = c.post(
            "/api/v1/ai/query",
            json={"q": "股价大于1元"},
            headers={"X-Forwarded-For": "1.2.3.4, 198.51.100.9, 10.1.2.3", "X-User-Id": "u42"},
        )
        assert resp.status_code == 200
        assert svc.seen["client_ip"] == "198.51.100.9" and svc.seen["ctx_uid"] == "u42"

        token = make_jwt({"uid": "u1", "typ": "access", "jti": "j1"})
        main_mod.app.state.rdb = FakeRedis({"revoke:access:j1"})
        assert (
            c.post(
                "/api/v1/ai/query",
                json={"q": "x"},
                headers={"X-User-Id": "u1", "Authorization": f"Bearer {token}"},
            ).status_code
            == 401
        )
        main_mod.app.state.rdb = FakeRedis({"auth:deleted:u1"})
        assert (
            c.post("/api/v1/ai/query", json={"q": "x"}, headers={"Authorization": f"Bearer {token}"}).status_code
            == 401
        )
        main_mod.app.state.rdb = FakeRedis(set())
        assert (
            c.post("/api/v1/ai/query", json={"q": "x"}, headers={"Authorization": f"Bearer {token}"}).status_code
            == 200
        )

        # Untrusted peer cannot spoof XFF or X-User-Id
        monkeypatch.setenv("HQ_TRUSTED_PROXIES", "127.0.0.1")
        r_untrusted = c.post(
            "/api/v1/ai/query", json={"q": "x"}, headers={"X-Forwarded-For": "1.2.3.4", "X-User-Id": "spoofed"}
        )
        assert r_untrusted.status_code == 200
        assert svc.seen["client_ip"] != "1.2.3.4" and svc.seen["ctx_uid"] == ""
    finally:
        main_mod.app.state.svc = old_svc
        main_mod.app.state.rdb = old_rdb


def test_jwt_keyring_kid_lookup_exp_typ_and_prod_fail_closed(monkeypatch):
    keyring = parse_jwt_keyring({"HQ_JWT_KEYS": "k1=sec1,k2=sec2"})
    t_k2 = make_jwt({"uid": "u1", "typ": "access", "jti": "j1"}, secret="sec2", kid="k2")
    claims = parse_jwt_claims(t_k2, keyring=keyring, require_signature=True)
    assert claims is not None and claims.uid == "u1" and claims.jti == "j1"

    assert parse_jwt_claims(make_jwt({"uid": "u1", "typ": "access"}, secret="sec2", kid="bad"), keyring=keyring) is None
    assert parse_jwt_uid(make_jwt({"uid": "u1", "typ": "refresh"}, secret="sec2", kid="k2"), keyring=keyring) is None
    assert parse_jwt_uid(make_jwt({"uid": "u1", "typ": "access", "exp": 1}, secret="sec2"), b"sec2", now=10) is None
    assert parse_jwt_uid(t_k2[:-2] + "AA", b"sec2") is None

    unsigned = make_jwt({"uid": "u1", "typ": "access"}, secret=None)
    assert parse_jwt_claims(unsigned, keyring=None, require_signature=True) is None

    monkeypatch.setenv("HQ_PROFILE", "prod")
    monkeypatch.delenv("HQ_JWT_KEYS", raising=False)
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    cfg = TrustedProxyConfig.from_env("127.0.0.1")
    assert resolve_user_id({"Authorization": f"Bearer {unsigned}"}, "127.0.0.1", cfg) is None

    monkeypatch.setenv("HQ_PROFILE", "dev")
    # Matching X-User-Id adopts JWT jti; mismatched uid does not
    assert resolve_identity({"X-User-Id": "u1", "Authorization": f"Bearer {t_k2}"}, "127.0.0.1", cfg).jti == "j1"
    assert resolve_identity({"X-User-Id": "u2", "Authorization": f"Bearer {t_k2}"}, "127.0.0.1", cfg).jti is None


def test_revocation_and_prod_gate_rejects_legacy_key_and_weak_ck_password(monkeypatch):
    assert run(identity_revoked(FakeRedis({"revoke:access:j1"}), "u1", "j1")) is True
    assert run(identity_revoked(FakeRedis({"auth:deleted:u1"}), "u1", "j1")) is True
    assert run(identity_revoked(None, "u1", "j1")) is False

    for name in (
        "HQ_MASTER_KEYS",
        "HQ_MASTER_KEY",
        "LLM_API_KEY",
        "INTERNAL_TOKEN",
        "HQ_JWT_SECRET",
        "HQ_JWT_KEYS",
        "HQ_CLICKHOUSE_PASSWORD",
    ):
        monkeypatch.delenv(name, raising=False)
    monkeypatch.setenv("HQ_PROFILE", "prod")
    monkeypatch.setenv("HQ_MASTER_KEY", "a" * 64)
    monkeypatch.setenv("INTERNAL_TOKEN", "tok")
    monkeypatch.setenv("HQ_JWT_KEYS", "k1=" + "b" * 64)
    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "strong-pass")
    with pytest.raises(RuntimeError):
        main_mod._prod_gate()

    monkeypatch.setenv("HQ_MASTER_KEYS", "k1=" + "a" * 64)
    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "hqpush")
    with pytest.raises(RuntimeError):
        main_mod._prod_gate()

    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "")
    with pytest.raises(RuntimeError):
        main_mod._prod_gate()

    monkeypatch.setenv("HQ_CLICKHOUSE_PASSWORD", "strong-pass")
    main_mod._prod_gate()
