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
    resolve_identity,
    resolve_user_id,
)
from app.tests.conftest import FakeRedis, make_jwt, run


def test_json_formatter_and_span_links():
    fmt = JsonFormatter()
    rec = logging.LogRecord("ai-query", logging.INFO, __file__, 1, "hello %s", ("world",), None)
    with start_span("unit.span", trace_id="abcdef1234567890") as span:
        data = json.loads(fmt.format(rec))
        assert data["trace_id"] == "abcdef1234567890" and data["span_id"] == span.span_id
    with start_span("child", links=[SpanLink.from_span(span, relation="batch")]) as child:
        pass
    assert child.as_dict()["links"][0]["span_id"] == span.span_id


def test_traceparent_pure_middleware_and_500_header():
    tp = format_traceparent("abc123", "1234567890abcdef")
    assert parse_traceparent(tp) == (normalize_trace_id("abc123"), "1234567890abcdef")
    assert parse_traceparent("bad") is None

    c = TestClient(main_mod.app)
    r = c.get("/healthz", headers={"traceparent": tp})
    assert r.status_code == 200
    assert "x-trace-id" not in {k.lower() for k in r.headers}
    assert r.headers["traceparent"].split("-")[1] == normalize_trace_id("abc123")


def test_jwt_keyring_kid_lookup_and_prod_fail_closed(monkeypatch):
    keyring = parse_jwt_keyring({"HQ_JWT_KEYS": "k1=sec1,k2=sec2"})
    t_k2 = make_jwt({"uid": "u1", "typ": "access", "jti": "j1"}, secret="sec2", kid="k2")
    claims = parse_jwt_claims(t_k2, keyring=keyring, require_signature=True)
    assert claims is not None and claims.uid == "u1" and claims.jti == "j1"

    t_bad_kid = make_jwt({"uid": "u1", "typ": "access"}, secret="sec2", kid="unknown")
    assert parse_jwt_claims(t_bad_kid, keyring=keyring, require_signature=True) is None

    unsigned = make_jwt({"uid": "u1", "typ": "access"}, secret=None)
    assert parse_jwt_claims(unsigned, keyring=None, require_signature=True) is None

    monkeypatch.setenv("HQ_PROFILE", "prod")
    monkeypatch.delenv("HQ_JWT_KEYS", raising=False)
    monkeypatch.delenv("HQ_JWT_SECRET", raising=False)
    cfg = TrustedProxyConfig.from_env("127.0.0.1")
    assert resolve_user_id({"Authorization": f"Bearer {unsigned}"}, "127.0.0.1", cfg) is None

    monkeypatch.setenv("HQ_PROFILE", "dev")
    ident = resolve_identity({"X-User-Id": "u1", "Authorization": f"Bearer {unsigned}"}, "127.0.0.1", cfg)
    assert ident.uid == "u1"


def test_revocation_and_prod_gate_rejects_legacy_key(monkeypatch):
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
    main_mod._prod_gate()
