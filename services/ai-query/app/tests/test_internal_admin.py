"""Unit tests for internal admin endpoints (guard, UniqueViolation, fewshot validation/404)."""
from __future__ import annotations

import os
from uuid import uuid4

import psycopg
from fastapi import FastAPI
from fastapi.testclient import TestClient

from app.api import internal


def _app(token: str | None = None, *, pool=None, fewshots=None) -> FastAPI:
    app = FastAPI()
    app.include_router(internal.router)
    app.include_router(internal.fewshot_router)
    app.state.pool = pool
    app.state.fewshots = fewshots
    if token is not None:
        os.environ["INTERNAL_TOKEN"] = token
    return app


def test_guard_fail_closed_and_wrong_token(monkeypatch):
    monkeypatch.delenv("INTERNAL_TOKEN", raising=False)
    c = TestClient(_app(None))
    assert c.get("/internal/v1/llm/providers").status_code == 403

    monkeypatch.setenv("INTERNAL_TOKEN", "tok-correct")
    c2 = TestClient(_app("tok-correct"))
    assert c2.get("/internal/v1/llm/providers", headers={"X-Internal-Token": "wrong"}).status_code == 401
    assert c2.get("/internal/v1/llm/providers", headers={"X-Internal-Token": "tok-correct"}).status_code == 503


def test_create_provider_unique_violation_returns_409(monkeypatch):
    monkeypatch.setenv("INTERNAL_TOKEN", "tok")
    monkeypatch.setenv("HQ_MASTER_KEYS", "k1=" + "a" * 64)

    class DupCursor:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            return False

        async def execute(self, sql, args=None):
            assert isinstance(args[-1], bool)
            raise psycopg.errors.UniqueViolation("duplicate key")

    class DupConn:
        async def __aenter__(self):
            return self

        async def __aexit__(self, *args):
            return False

        def cursor(self):
            return DupCursor()

    class DupPool:
        def connection(self):
            return DupConn()

    c = TestClient(_app("tok", pool=DupPool()))
    r = c.post(
        "/internal/v1/llm/providers",
        headers={"X-Internal-Token": "tok"},
        json={"name": "ark", "base_url": "https://x.test/v1", "api_key": "k", "enabled": True},
    )
    assert r.status_code == 409 and r.json()["code"] == 40902


def test_patch_fewshot_rejects_unknown_and_returns_404_when_missing(monkeypatch):
    monkeypatch.setenv("INTERNAL_TOKEN", "tok")

    class MissingFewshots:
        async def set_condition(self, sample_id, canonical):
            return False

        async def set_status(self, sample_id, status):
            return False

    c = TestClient(_app("tok", pool=object(), fewshots=MissingFewshots()))
    sid = str(uuid4())
    unk = c.patch(
        f"/internal/v1/fewshot/{sid}",
        headers={"X-Internal-Token": "tok"},
        json={"condition_json": '{"type":"UNKNOWN","mode":"explain","explain":"x"}'},
    )
    assert unk.status_code == 400 and unk.json()["code"] == 40010

    missing = c.patch(
        f"/internal/v1/fewshot/{sid}",
        headers={"X-Internal-Token": "tok"},
        json={"status": "ACTIVE"},
    )
    assert missing.status_code == 404 and missing.json()["code"] == 40401
