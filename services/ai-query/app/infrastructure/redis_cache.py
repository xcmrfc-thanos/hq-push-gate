"""Async Redis cache storing normalized NL-to-condition results (30 min TTL).

Only validated condition objects and ``UnknownResult`` entries are cached; market quotes
are always queried live from ClickHouse.
"""
from __future__ import annotations

import json
import os

import redis.asyncio as aioredis

TTL_SECONDS = 1800


class CondCache:
    def __init__(self, url: str | None = None, rdb=None) -> None:
        if rdb is not None:
            self.r = rdb
            self._owns_rdb = False
        else:
            url = url or os.environ.get("HQ_REDIS_URL", "redis://127.0.0.1:23002/0")
            self.r = aioredis.from_url(url, socket_timeout=2, decode_responses=True)
            self._owns_rdb = True

    async def get(self, key: str) -> dict | None:
        try:
            v = await self.r.get(key)
        except aioredis.RedisError:
            return None  # 缓存不可用降级直查
        if not v:
            return None
        try:
            return json.loads(v)
        except json.JSONDecodeError:
            return None

    async def put(self, key: str, payload: dict) -> None:
        try:
            await self.r.set(key, json.dumps(payload, ensure_ascii=False), ex=TTL_SECONDS)
        except aioredis.RedisError:
            pass  # 缓存失败不影响主流程

    async def aclose(self) -> None:
        """仅关闭本实例自建的连接池；复用 lifespan rdb 时为空操作。"""
        if not self._owns_rdb:
            return
        try:
            await self.r.aclose()
        except aioredis.RedisError:
            pass
