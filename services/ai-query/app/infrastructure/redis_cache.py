"""Async Redis cache storing normalized NL-to-condition and chat results (30 min TTL).

When ``rdb=None`` (and no explicit ``url`` is provided), degrades cleanly to a bounded
in-process TTL cache without auto-dialing ``HQ_REDIS_URL``.
"""
from __future__ import annotations

import json
import time
from typing import Any

import redis.asyncio as aioredis

TTL_SECONDS = 1800
_MAX_MEM_ENTRIES = 1024


class CondCache:
    """Condition and chat DSL cache backed by Redis with safe in-process degradation."""

    def __init__(
        self,
        url: str | None = None,
        rdb: Any = None,
        *,
        ttl_seconds: int = TTL_SECONDS,
        max_mem_entries: int = _MAX_MEM_ENTRIES,
    ) -> None:
        self._ttl = max(1, int(ttl_seconds))
        self._max_mem_entries = max(1, int(max_mem_entries))
        self._mem: dict[str, tuple[float, dict[str, Any]]] = {}
        if rdb is not None:
            self.r: Any = rdb
            self._owns_rdb = False
        elif url is not None:
            self.r = aioredis.from_url(url, socket_timeout=2, decode_responses=True)
            self._owns_rdb = True
        else:
            # Degrade cleanly when Redis is unavailable; never auto-dial HQ_REDIS_URL.
            self.r = None
            self._owns_rdb = False

    def _prune_mem(self, now: float) -> None:
        expired = [k for k, (exp, _v) in self._mem.items() if now >= exp]
        for k in expired:
            self._mem.pop(k, None)
        if len(self._mem) > self._max_mem_entries:
            excess = len(self._mem) - self._max_mem_entries
            for k in list(self._mem.keys())[:excess]:
                self._mem.pop(k, None)

    async def get(self, key: str) -> dict[str, Any] | None:
        if self.r is None:
            now = time.monotonic()
            hit = self._mem.get(key)
            if hit is None:
                return None
            if now >= hit[0]:
                self._mem.pop(key, None)
                return None
            return dict(hit[1])
        try:
            v = await self.r.get(key)
        except aioredis.RedisError:
            return None
        if not v:
            return None
        try:
            return json.loads(v)
        except json.JSONDecodeError:
            return None

    async def put(self, key: str, payload: dict[str, Any], ttl_seconds: int | None = None) -> None:
        ttl = max(1, int(ttl_seconds)) if ttl_seconds is not None else self._ttl
        if self.r is None:
            now = time.monotonic()
            self._prune_mem(now)
            self._mem[key] = (now + ttl, dict(payload))
            if len(self._mem) > self._max_mem_entries:
                self._prune_mem(now)
            return
        try:
            await self.r.set(key, json.dumps(payload, ensure_ascii=False), ex=ttl)
        except aioredis.RedisError:
            pass

    async def aclose(self) -> None:
        """Close only self-owned Redis connections; shared or degraded instances are no-ops."""
        if not self._owns_rdb or self.r is None:
            return
        try:
            await self.r.aclose()
        except aioredis.RedisError:
            pass
