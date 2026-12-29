"""LLM gateway: smooth weighted round-robin, circuit breaker state machine, and daily quotas."""
from __future__ import annotations

import asyncio
import datetime as _dt
import time
from typing import Any

import httpx
from prometheus_client import Counter, Histogram

from .llm import Channel, LLMError, complete_once
from .tracing import current_client_ip, current_user_id, start_span

CST = _dt.timezone(_dt.timedelta(hours=8))

FAIL_THRESHOLD = 5
COOLDOWN_BASE_S = 60
COOLDOWN_MAX_S = 600
AUTH_COOLDOWN_S = 300
RATE_COOLDOWN_S = 60
MAX_ATTEMPTS = 3
FAIL_WINDOW_TTL_S = 300

_REQS = Counter("llm_upstream_requests_total", "LLM channel request outcomes", ["channel", "result"])
_LAT = Histogram(
    "llm_upstream_seconds",
    "LLM channel request latency in seconds",
    ["channel"],
    buckets=(0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30),
)


class GatewayConfig:
    """Routing, concurrency, circuit breaker, and prewarm settings for ``LLMGateway``."""

    def __init__(
        self,
        max_attempts: int = MAX_ATTEMPTS,
        max_concurrency: int = 10,
        fail_threshold: int = FAIL_THRESHOLD,
        prewarm_interval: float = 60.0,
    ) -> None:
        self.max_attempts = max_attempts
        self.max_concurrency = max_concurrency
        self.fail_threshold = fail_threshold
        self.prewarm_interval = prewarm_interval


def _cst_midnight_ttl() -> int:
    now = _dt.datetime.now(CST)
    nxt = (now + _dt.timedelta(days=1)).replace(hour=0, minute=0, second=0, microsecond=0)
    return max(1, int((nxt - now).total_seconds()))


class WeightedRoundRobinSelector:
    """Nginx-style smooth weighted round-robin strategy with stale channel pruning."""

    def __init__(self) -> None:
        self._cur_weight: dict[str, int] = {}

    def select_order(self, channels: list[Channel]) -> list[Channel]:
        """Return ``channels`` ordered with the selected primary channel first."""
        if not channels:
            return []
        active_ids = {c.model_db_id for c in channels}
        for stale_id in [cid for cid in self._cur_weight if cid not in active_ids]:
            self._cur_weight.pop(stale_id, None)

        total = sum(c.weight for c in channels)
        best = channels[0]
        for ch in channels:
            self._cur_weight[ch.model_db_id] = self._cur_weight.get(ch.model_db_id, 0) + ch.weight
            if self._cur_weight[ch.model_db_id] > self._cur_weight[best.model_db_id]:
                best = ch
        self._cur_weight[best.model_db_id] -= total
        rest = sorted((c for c in channels if c is not best), key=lambda c: (-c.weight, c.model_db_id))
        return [best, *rest]


class CircuitBreakerState:
    """Per-channel failure/cooldown state machine backed by Redis with TTL-aware memory fallback."""

    def __init__(self, rdb: Any = None, fail_window_ttl_s: int = FAIL_WINDOW_TTL_S) -> None:
        self._rdb = rdb
        self._fail_window_ttl_s = max(1, int(fail_window_ttl_s))
        self._mem: dict[str, tuple[int, float]] = {}
        self._dirty: set[str] = set()

    def _prune_expired(self, now: float) -> None:
        for key in [k for k, (_v, exp) in self._mem.items() if exp and now > exp]:
            self._mem.pop(key, None)

    def prune_channels(self, active_ids: set[str]) -> None:
        """Remove in-memory entries belonging to deleted or disabled channel IDs."""
        for key in list(self._mem.keys()):
            parts = key.split(":")
            if len(parts) >= 4 and parts[2] not in active_ids:
                self._mem.pop(key, None)
        self._dirty &= active_ids

    async def _incr(self, key: str, ttl: int) -> int:
        if self._rdb is not None:
            try:
                n = int(await self._rdb.incr(key))
                if ttl > 0:
                    await self._rdb.expire(key, ttl)
                return n
            except Exception:  # noqa: BLE001 fall back to in-memory counters
                pass
        now = time.monotonic()
        self._prune_expired(now)
        val, exp = self._mem.get(key, (0, 0.0))
        if exp and now > exp:
            val = 0
        new_exp = now + ttl if ttl > 0 else 0.0
        self._mem[key] = (val + 1, new_exp)
        return val + 1

    async def fail_count_incr(self, ch_id: str) -> int:
        self._dirty.add(ch_id)
        return await self._incr(f"llm:ch:{ch_id}:fail", self._fail_window_ttl_s)

    async def cooldown(self, ch_id: str, seconds: float) -> None:
        self._dirty.add(ch_id)
        key = f"llm:ch:{ch_id}:cooldown"
        if self._rdb is not None:
            try:
                await self._rdb.set(key, "1", ex=max(1, int(seconds)))
                return
            except Exception:  # noqa: BLE001
                pass
        now = time.monotonic()
        self._prune_expired(now)
        self._mem[key] = (1, now + max(0.001, float(seconds)))

    async def in_cooldown(self, ch_id: str) -> bool:
        key = f"llm:ch:{ch_id}:cooldown"
        if self._rdb is not None:
            try:
                return bool(await self._rdb.exists(key))
            except Exception:  # noqa: BLE001
                pass
        now = time.monotonic()
        self._prune_expired(now)
        val, exp = self._mem.get(key, (0, 0.0))
        return val > 0 and now <= exp

    async def in_cooldown_batch(self, channel_ids: list[str]) -> set[str]:
        """Check cooldown state for all ``channel_ids`` in a single Redis MGET round-trip."""
        if not channel_ids:
            return set()
        if self._rdb is not None:
            keys = [f"llm:ch:{cid}:cooldown" for cid in channel_ids]
            try:
                vals = await self._rdb.mget(keys)
                cooled = {cid for cid, v in zip(channel_ids, vals, strict=False) if v is not None}
                self._dirty |= cooled
                return cooled
            except Exception:  # noqa: BLE001 fall back to in-memory check
                pass
        now = time.monotonic()
        self._prune_expired(now)
        cooled_mem: set[str] = set()
        for cid in channel_ids:
            val, exp = self._mem.get(f"llm:ch:{cid}:cooldown", (0, 0.0))
            if val > 0 and now <= exp:
                cooled_mem.add(cid)
        return cooled_mem

    async def mark_success(self, ch_id: str) -> None:
        """Reset failure/cooldown keys only if this channel previously experienced failures."""
        if ch_id not in self._dirty:
            return
        await self.reset(ch_id)

    async def reset(self, ch_id: str) -> None:
        self._dirty.discard(ch_id)
        for key in (f"llm:ch:{ch_id}:fail", f"llm:ch:{ch_id}:cooldown"):
            if self._rdb is not None:
                try:
                    await self._rdb.delete(key)
                except Exception:  # noqa: BLE001
                    pass
            self._mem.pop(key, None)


_QUOTA_CHECK_AND_INCR_LUA = """
local ttl = tonumber(ARGV[1])
for i = 1, #KEYS do
  local limit = tonumber(ARGV[i + 1])
  local cur = tonumber(redis.call('GET', KEYS[i]) or '0')
  if limit > 0 and cur >= limit then
    return {0, i}
  end
end
for i = 1, #KEYS do
  redis.call('INCR', KEYS[i])
  redis.call('EXPIRE', KEYS[i], ttl)
end
return {1, 0}
"""


class DailyQuotaLimiter:
    """Atomic per-user, per-IP, and global daily quota limiter (0 disables a dimension)."""

    MEM_ENTRY_LIMIT = 10000

    def __init__(
        self,
        rdb: Any = None,
        daily_global: int = 0,
        daily_per_ip: int = 0,
        daily_per_user: int = 0,
        max_mem_entries: int = MEM_ENTRY_LIMIT,
    ) -> None:
        self._rdb = rdb
        self.daily_global = daily_global
        self.daily_per_ip = daily_per_ip
        self.daily_per_user = daily_per_user
        self._mem: dict[str, int] = {}
        self._mem_date: str | None = None
        self._max_mem_entries = max(1, int(max_mem_entries))

    def _prune_mem(self, date: str) -> None:
        suffix = f":{date}"
        for key in [k for k in self._mem if not k.endswith(suffix)]:
            self._mem.pop(key, None)
        if len(self._mem) > self._max_mem_entries:
            excess = len(self._mem) - self._max_mem_entries
            for key in list(self._mem.keys())[:excess]:
                self._mem.pop(key, None)

    async def check_and_incr(self, client_ip: str | None = None, user_id: str | None = None) -> None:
        """Check all enabled quota dimensions and increment atomically only if all pass."""
        date = _dt.datetime.now(CST).strftime("%Y%m%d")
        ttl = _cst_midnight_ttl()
        if self._mem_date != date:
            self._prune_mem(date)
            self._mem_date = date
        elif len(self._mem) > self._max_mem_entries:
            self._prune_mem(date)

        dims: list[tuple[str, int, str]] = []
        if self.daily_per_user > 0 and user_id:
            dims.append((f"llm:quota:user:{user_id}:{date}", self.daily_per_user, "llm user daily quota exceeded"))
        if self.daily_per_ip > 0 and client_ip:
            dims.append((f"llm:quota:ip:{client_ip}:{date}", self.daily_per_ip, "llm ip daily quota exceeded"))
        if self.daily_global > 0:
            dims.append((f"llm:quota:global:{date}", self.daily_global, "llm daily quota exceeded"))
        if not dims:
            return

        if self._rdb is not None:
            try:
                keys = [d[0] for d in dims]
                limits = [str(d[1]) for d in dims]
                res = await self._rdb.eval(_QUOTA_CHECK_AND_INCR_LUA, len(keys), *keys, str(ttl), *limits)
                ok = int(res[0]) if isinstance(res, (list, tuple)) else int(res)
                if not ok:
                    idx = int(res[1]) if isinstance(res, (list, tuple)) and len(res) > 1 else 1
                    raise LLMError(dims[idx - 1][2], status=429, retry_after=ttl)
                return
            except LLMError:
                raise
            except Exception:  # noqa: BLE001 fall back to in-memory counters
                pass

        for key, limit, msg in dims:
            if self._mem.get(key, 0) >= limit:
                raise LLMError(msg, status=429, retry_after=ttl)
        for key, _, _ in dims:
            self._mem[key] = self._mem.get(key, 0) + 1
        if len(self._mem) > self._max_mem_entries:
            self._prune_mem(date)


class LLMGateway:
    """Multi-channel LLM gateway combining selection strategy, circuit breaking, and quotas."""

    def __init__(
        self,
        repo: Any,
        http: httpx.AsyncClient,
        state: CircuitBreakerState | None = None,
        quota: DailyQuotaLimiter | None = None,
        cfg: GatewayConfig | None = None,
        selector: WeightedRoundRobinSelector | None = None,
    ) -> None:
        self._repo = repo
        self._http = http
        self._state = state or CircuitBreakerState(None)
        self._quota = quota or DailyQuotaLimiter(None, 0, 0)
        self._cfg = cfg or GatewayConfig()
        self._selector = selector or WeightedRoundRobinSelector()
        self._sem = asyncio.Semaphore(self._cfg.max_concurrency)

    async def complete(
        self,
        system: str,
        user: str,
        max_tokens: int = 300,
        client_ip: str | None = None,
        user_id: str | None = None,
    ) -> tuple[str, str]:
        """Execute completion with failover across healthy channels; returns ``(content, channel_name)``."""
        if client_ip is None:
            client_ip = current_client_ip() or None
        if user_id is None:
            user_id = current_user_id() or None

        all_channels = await self._repo.list_channels("chat")
        self._state.prune_channels({c.model_db_id for c in all_channels})
        cooled = await self._state.in_cooldown_batch([c.model_db_id for c in all_channels])
        channels = [c for c in all_channels if c.model_db_id not in cooled]
        if not channels:
            raise LLMError("no available llm channel")
        # Check channel availability BEFORE deducting daily quota.
        await self._quota.check_and_incr(client_ip, user_id)

        tried_ids: set[str] = set()
        last_err: LLMError | None = None
        for ch in self._selector.select_order(channels):
            if len(tried_ids) >= self._cfg.max_attempts:
                break
            if ch.model_db_id in tried_ids:
                continue
            tried_ids.add(ch.model_db_id)
            try:
                async with self._sem:
                    t0 = time.monotonic()
                    with start_span(
                        "llm.complete",
                        kind="client",
                        attributes={
                            "llm.channel": ch.name,
                            "llm.model": ch.model_id,
                            "llm.endpoint": ch.model_db_id,
                        },
                    ) as span:
                        text = await complete_once(self._http, ch, system, user, max_tokens)
                        span.set_attribute("llm.channel.selected", ch.model_db_id)
                    _LAT.labels(ch.name).observe(time.monotonic() - t0)
                _REQS.labels(ch.name, "ok").inc()
                await self._state.mark_success(ch.model_db_id)
                return text, ch.name
            except LLMError as exc:
                _REQS.labels(ch.name, "fail").inc()
                last_err = exc
                await self._penalize(ch, exc)
        raise last_err or LLMError("all llm channels failed")

    async def _penalize(self, ch: Channel, err: LLMError) -> None:
        if err.status in (401, 403):
            await self._state.cooldown(ch.model_db_id, AUTH_COOLDOWN_S)
            return
        if err.status == 429:
            await self._state.cooldown(ch.model_db_id, RATE_COOLDOWN_S)
            return
        n = await self._state.fail_count_incr(ch.model_db_id)
        if n >= self._cfg.fail_threshold:
            cd = min(COOLDOWN_BASE_S * (2 ** (n - self._cfg.fail_threshold)), COOLDOWN_MAX_S)
            await self._state.cooldown(ch.model_db_id, cd)

    async def prewarm(self) -> None:
        """Warm DNS/TCP/TLS connections for all configured chat channels."""
        for ch in await self._repo.list_channels("chat"):
            try:
                await self._http.get(
                    f"{ch.base_url}/models",
                    headers={"Authorization": f"Bearer {ch.api_key}", "User-Agent": ch.user_agent},
                )
            except Exception:  # noqa: BLE001 prewarm failures are non-fatal
                pass

    async def prewarm_loop(self, interval: float | None = None) -> None:
        """Periodically prewarm channel connections until cancelled."""
        while True:
            await self.prewarm()
            await asyncio.sleep(interval or self._cfg.prewarm_interval)
