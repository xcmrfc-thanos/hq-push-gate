"""PostgreSQL repository for ``llm_provider`` and ``llm_model`` routing channels."""
from __future__ import annotations

import asyncio
import json
import time
from collections.abc import Mapping
from typing import Any

from psycopg.rows import dict_row
from psycopg_pool import AsyncConnectionPool

from .llm import DEFAULT_USER_AGENT, Channel, channel_from_env, llm_env
from .secrets import SecretError, decrypt, validate_base_url

CACHE_TTL_SECONDS = 30.0


class ChannelRepo:
    """Cached channel repository falling back to environment configuration when DB is unavailable."""

    def __init__(
        self,
        pool: AsyncConnectionPool | None = None,
        env: Mapping[str, str] | None = None,
        ttl: float = CACHE_TTL_SECONDS,
    ) -> None:
        self._pool = pool
        self._env: dict[str, str] = dict(env) if env is not None else llm_env()
        self._ttl = ttl
        self._cache: dict[str, tuple[float, list[Channel]]] = {}
        self._lock = asyncio.Lock()

    def invalidate(self) -> None:
        """Clear the in-process channel cache after an admin mutation."""
        self._cache.clear()

    async def list_channels(self, model_type: str = "chat") -> list[Channel]:
        """Return enabled channels for ``model_type``, cached for ``ttl`` seconds."""
        async with self._lock:
            now = time.monotonic()
            hit = self._cache.get(model_type)
            if hit and now - hit[0] < self._ttl:
                return hit[1]
            channels = await self._fetch(model_type)
            self._cache[model_type] = (now, channels)
            return channels

    async def _fetch(self, model_type: str) -> list[Channel]:
        if self._pool is None:
            return self._env_fallback()
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor(row_factory=dict_row) as cur:
                    await cur.execute(
                        """
SELECT m.id::text AS model_db_id, p.name AS provider_name, p.base_url,
       p.api_key_enc, p.extra, m.model_id, m.weight, m.max_tokens
FROM llm_model m
JOIN llm_provider p ON p.id = m.provider_id
WHERE m.enabled = TRUE AND p.enabled = TRUE AND m.model_type = %s
ORDER BY m.weight DESC, m.id
""",
                        (model_type,),
                    )
                    rows: list[dict[str, Any]] = list(await cur.fetchall())
        except Exception:  # noqa: BLE001 degrade to env fallback if DB is unreachable
            return self._env_fallback()
        if not rows:
            return self._env_fallback()
        out: list[Channel] = []
        for r in rows:
            try:
                out.append(
                    Channel(
                        model_db_id=str(r["model_db_id"]),
                        name=f"{r['provider_name']}/{r['model_id']}",
                        base_url=validate_base_url(str(r["base_url"]), allow_private=True),
                        api_key=decrypt(str(r["api_key_enc"])),
                        model_id=str(r["model_id"]),
                        weight=max(1, int(r["weight"] or 1)),
                        max_tokens_cap=max(64, int(r["max_tokens"] or 2048)),
                        **_extra_fields(r["extra"], str(r["provider_name"])),
                    )
                )
            except (SecretError, ValueError, TypeError):
                continue
        return out or self._env_fallback()

    def _env_fallback(self) -> list[Channel]:
        ch = channel_from_env(self._env)
        return [ch] if ch else []


def _extra_fields(extra: Any, provider_name: str) -> dict[str, Any]:
    """Extract optional ``user_agent`` and provider-specific flags from JSON metadata."""
    fields: dict[str, Any] = {}
    if not extra:
        return fields
    try:
        data = json.loads(extra) if isinstance(extra, str) else extra
    except ValueError:
        return fields
    if not isinstance(data, dict):
        return fields
    if data.get("user_agent"):
        fields["user_agent"] = str(data["user_agent"])
    elif provider_name != "ark":
        fields["user_agent"] = DEFAULT_USER_AGENT
    if provider_name == "ark" and "thinking" in data:
        fields["thinking"] = bool(data["thinking"])
    return fields
