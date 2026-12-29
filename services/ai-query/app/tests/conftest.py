"""Shared test fixtures, fakes, and helpers for the ai-query test suite."""
from __future__ import annotations

import asyncio
import base64
import hashlib
import hmac
import json
from typing import Any


def run(coro: Any) -> Any:
    """Run an async coroutine in a fresh event loop."""
    return asyncio.run(coro)


def b64url(data: bytes) -> str:
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode("ascii")


def make_jwt(
    payload: dict[str, Any],
    secret: str | None = None,
    *,
    alg: str = "HS256",
    kid: str | None = None,
) -> str:
    """Build a signed or unsigned JWT for unit tests."""
    hdr: dict[str, Any] = {"alg": alg, "typ": "JWT"}
    if kid is not None:
        hdr["kid"] = kid
    header = b64url(json.dumps(hdr, separators=(",", ":")).encode())
    body = b64url(json.dumps(payload, separators=(",", ":")).encode())
    signing = f"{header}.{body}".encode("ascii")
    sig = hmac.new(secret.encode("utf-8"), signing, hashlib.sha256).digest() if secret else b""
    return f"{header}.{body}.{b64url(sig)}"


class FakeLLM:
    def __init__(self, reply: str) -> None:
        self.reply = reply
        self.prompts: list[str] = []
        self.systems: list[str] = []
        self.max_tokens: list[int] = []
        self.calls = 0

    async def complete(
        self,
        system: str,
        user: str,
        max_tokens: int = 300,
        client_ip: str | None = None,
    ) -> tuple[str, str]:
        self.calls += 1
        self.systems.append(system)
        self.prompts.append(user)
        self.max_tokens.append(max_tokens)
        return self.reply, "fake"


class FakeCK:
    def __init__(
        self,
        rows: list[dict[str, Any]] | None = None,
        preview: dict[str, Any] | None = None,
    ) -> None:
        self.rows = rows or []
        self.preview = preview
        self.last_cond: Any = None
        self.last_market: str | None = None
        self.last_sort_by: str | None = None
        self.last_allowed: list[str] | None = None
        self.last_limit: int | None = None
        self.calls = 0
        self.preview_calls: list[dict[str, Any]] = []

    async def screen(
        self,
        cond: Any,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        allowed_symbols: list[str] | None = None,
    ) -> list[dict[str, Any]]:
        self.calls += 1
        self.last_cond = cond
        self.last_market = market
        self.last_sort_by = sort_by
        self.last_allowed = allowed_symbols
        self.last_limit = limit
        return list(self.rows)

    async def preview_frequency(
        self,
        cond: Any,
        market: str = "A_SHARE",
        days: int = 30,
        allowed_symbols: list[str] | None = None,
    ) -> dict[str, Any]:
        self.preview_calls.append(
            {"cond": cond, "market": market, "days": days, "allowed_symbols": allowed_symbols}
        )
        if self.preview is not None:
            return dict(self.preview)
        return {
            "days": days,
            "avg_daily": 3.33,
            "max_daily": 6,
            "min_daily": 1,
            "recent": [{"date": "2026-06-01", "hits": 1}, {"date": "2026-06-02", "hits": 6}],
            "note": "纯实时行情条件按近 30 个交易日日频数据近似估算，实际命中以实时快照为准",
        }

    async def ping(self) -> bool:
        return True


class FakeSymbolMeta:
    def __init__(
        self,
        mapping: dict[str, dict[str, Any]] | None = None,
        filtered: list[str] | None = None,
    ) -> None:
        self.mapping = mapping or {}
        self.filtered = filtered

    async def lookup(self, market: str, symbols: list[str]) -> dict[str, dict[str, Any]]:
        return {s: self.mapping[s] for s in symbols if s in self.mapping}

    async def filter_symbols(self, market: str, filters: Any) -> list[str] | None:
        return self.filtered


class FakeCache:
    def __init__(self) -> None:
        self.data: dict[str, Any] = {}

    async def get(self, key: str) -> Any:
        return self.data.get(key)

    async def put(self, key: str, payload: dict[str, Any]) -> None:
        self.data[key] = payload


class FakeRedis:
    def __init__(self, keys: set[str] | None = None) -> None:
        self.keys = keys or set()
        self.closed = False
        self.data: dict[str, str] = {}
        self.eval_calls: list[tuple[Any, ...]] = []
        self.exists_calls: list[tuple[str, ...]] = []
        self.mget_calls: list[list[str]] = []
        self.delete_calls: list[str] = []
        self.set_calls: list[tuple[str, str, int | None]] = []

    async def exists(self, *keys: str) -> int:
        self.exists_calls.append(keys)
        return sum(1 for k in keys if k in self.keys or k in self.data)

    async def mget(self, keys: list[str]) -> list[str | None]:
        self.mget_calls.append(list(keys))
        return [self.data.get(k) if k in self.data else ("1" if k in self.keys else None) for k in keys]

    async def delete(self, key: str) -> int:
        self.delete_calls.append(key)
        removed = 1 if (key in self.data or key in self.keys) else 0
        self.data.pop(key, None)
        self.keys.discard(key)
        return removed

    async def get(self, key: str) -> str | None:
        return self.data.get(key)

    async def set(self, key: str, value: str, ex: int | None = None) -> None:
        self.set_calls.append((key, value, ex))
        self.data[key] = value

    async def eval(self, script: str, numkeys: int, *args: Any) -> list[int]:
        self.eval_calls.append((script, numkeys, args))
        return [1, 0]

    async def ping(self) -> bool:
        return True

    async def aclose(self) -> None:
        self.closed = True


class RecordingCursor:
    def __init__(self, executed: list[tuple[str, Any]], row: Any = None, rowcount: int = 1) -> None:
        self.executed = executed
        self._row = row
        self.rowcount = rowcount

    async def __aenter__(self) -> RecordingCursor:
        return self

    async def __aexit__(self, *args: Any) -> bool:
        return False

    async def execute(self, sql: str, args: Any = None) -> None:
        self.executed.append((sql, args))

    async def fetchone(self) -> Any:
        sql = self.executed[-1][0]
        return self._row if sql.lstrip().startswith("SELECT") else None

    async def fetchall(self) -> list[Any]:
        return []


class RecordingConn:
    def __init__(self, executed: list[tuple[str, Any]], row: Any = None, rowcount: int = 1) -> None:
        self.executed = executed
        self._row = row
        self._rowcount = rowcount

    async def __aenter__(self) -> RecordingConn:
        return self

    async def __aexit__(self, *args: Any) -> bool:
        return False

    def cursor(self, *args: Any, **kwargs: Any) -> RecordingCursor:
        return RecordingCursor(self.executed, self._row, self._rowcount)


class RecordingPool:
    def __init__(self, row: Any = None, rowcount: int = 1) -> None:
        self.executed: list[tuple[str, Any]] = []
        self._row = row
        self._rowcount = rowcount

    def connection(self) -> RecordingConn:
        return RecordingConn(self.executed, self._row, self._rowcount)
