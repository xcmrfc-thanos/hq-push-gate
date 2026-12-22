"""LLM 网关（docs/12 B16-A2）：平滑加权轮询 + 冷却熔断 + 日配额 + 并发帽 + TLS 预热。

熔断口径（状态存 Redis 跨副本共享，键 llm:ch:{id}:fail / llm:ch:{id}:cooldown；Redis 不可用降级进程内）：
- 连续失败 ≥5 → 冷却 60s×2^n（封顶 600s），冷却 TTL 过期即半开放行；
- 401/403（坏凭据）直接冷却 300s；429 冷却 60s；成功清零。
日配额（防刷量，缺陷 #22）：llm:quota:global:{date} 与 llm:quota:ip:{ip}:{date}，CST 午夜过期；
per-user 配额待 B17 统一转发 uid 后升级（docs/12 §1.1）。
"""
from __future__ import annotations

import asyncio
import datetime as _dt

import httpx
from prometheus_client import Counter, Histogram

from .llm import Channel, LLMError, complete_once
from .tracing import current_client_ip, current_user_id, start_span

CST = _dt.timezone(_dt.timedelta(hours=8))

FAIL_THRESHOLD = 5
COOLDOWN_BASE_S = 60
COOLDOWN_MAX_S = 600
AUTH_COOLDOWN_S = 300      # 401/403 坏凭据：短期重试无意义
RATE_COOLDOWN_S = 60       # 429：歇一分钟再回来
MAX_ATTEMPTS = 3           # 单请求最多试 3 个不同渠道

_REQS = Counter("llm_upstream_requests_total", "LLM 渠道请求结果数", ["channel", "result"])
_LAT = Histogram("llm_upstream_seconds", "LLM 渠道请求耗时秒", ["channel"],
                 buckets=(0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30))


class GatewayConfig:
    def __init__(self, max_attempts: int = MAX_ATTEMPTS, max_concurrency: int = 10,
                 fail_threshold: int = FAIL_THRESHOLD,
                 daily_global: int = 2000, daily_per_ip: int = 50,
                 prewarm_interval: float = 60.0) -> None:
        self.max_attempts = max_attempts
        self.max_concurrency = max_concurrency
        self.fail_threshold = fail_threshold
        self.daily_global = daily_global
        self.daily_per_ip = daily_per_ip
        self.prewarm_interval = prewarm_interval


def _cst_midnight_ttl() -> int:
    now = _dt.datetime.now(CST)
    nxt = (now + _dt.timedelta(days=1)).replace(hour=0, minute=0, second=0, microsecond=0)
    return max(1, int((nxt - now).total_seconds()))


class ChannelState:
    """失败计数与冷却：Redis SETEX/INCR（跨副本一致），Redis 不可用降级进程内 dict。"""

    def __init__(self, rdb=None) -> None:
        self._rdb = rdb
        self._mem: dict[str, tuple[int, float]] = {}  # key -> (value, 过期 epoch)；value=0 表冷却标记

    async def _incr(self, key: str, ttl: int = 0) -> int:
        if self._rdb is not None:
            try:
                n = int(await self._rdb.incr(key))
                if ttl:
                    await self._rdb.expire(key, ttl)
                return n
            except Exception:  # noqa: BLE001 Redis 降级
                pass
        val, exp = self._mem.get(key, (0, 0.0))
        import time as _t
        if exp and _t.monotonic() > exp:
            val = 0
        self._mem[key] = (val + 1, exp)
        return val + 1

    async def fail_count_incr(self, ch_id: str) -> int:
        return await self._incr(f"llm:ch:{ch_id}:fail")

    async def cooldown(self, ch_id: str, seconds: int) -> None:
        key = f"llm:ch:{ch_id}:cooldown"
        if self._rdb is not None:
            try:
                await self._rdb.set(key, "1", ex=max(1, int(seconds)))
                return
            except Exception:  # noqa: BLE001
                pass
        import time as _t
        self._mem[key] = (1, _t.monotonic() + max(0.001, seconds))

    async def in_cooldown(self, ch_id: str) -> bool:
        key = f"llm:ch:{ch_id}:cooldown"
        if self._rdb is not None:
            try:
                return bool(await self._rdb.exists(key))
            except Exception:  # noqa: BLE001
                pass
        import time as _t
        val, exp = self._mem.get(key, (0, 0.0))
        return val > 0 and _t.monotonic() <= exp

    async def reset(self, ch_id: str) -> None:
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


class Quota:
    """日配额计数（0=不限）：先到先得，超限抛 LLMError(status=429, retry_after=距 CST 午夜秒)。

    维度顺序：per_user -> per_ip -> global；任一维度超限时不扣减任何维度配额（Redis 原子 Lua /
    内存模式先全量检查再统一 +1）。user_id 来自可信代理转发的 X-User-Id 或已验签/可信来源 JWT uid claim。
    """

    MEM_ENTRY_LIMIT = 10000

    def __init__(self, rdb=None, daily_global: int = 0, daily_per_ip: int = 0,
                 daily_per_user: int = 0, max_mem_entries: int = MEM_ENTRY_LIMIT) -> None:
        self._rdb = rdb
        self.daily_global = daily_global
        self.daily_per_ip = daily_per_ip
        self.daily_per_user = daily_per_user
        self._mem: dict[str, int] = {}
        self._mem_date: str | None = None
        self._max_mem_entries = max(1, int(max_mem_entries))

    def _prune_mem(self, date: str) -> None:
        """清理历史日期键并按上限淘汰最旧条目，避免 Redis 降级时内存无界增长。"""
        suffix = f":{date}"
        for key in [k for k in self._mem if not k.endswith(suffix)]:
            self._mem.pop(key, None)
        if len(self._mem) > self._max_mem_entries:
            excess = len(self._mem) - self._max_mem_entries
            for key in list(self._mem.keys())[:excess]:
                self._mem.pop(key, None)

    async def check_and_incr(self, client_ip: str | None = None, user_id: str | None = None) -> None:
        date = _dt.datetime.now(CST).strftime("%Y%m%d")
        ttl = _cst_midnight_ttl()
        if self._mem_date != date:
            self._prune_mem(date)
            self._mem_date = date
        elif len(self._mem) > self._max_mem_entries:
            self._prune_mem(date)
        dims: list[tuple[str, int, str]] = []
        if self.daily_per_user > 0 and user_id:
            dims.append((f"llm:quota:user:{user_id}:{date}", self.daily_per_user,
                         "llm user daily quota exceeded"))
        if self.daily_per_ip > 0 and client_ip:
            dims.append((f"llm:quota:ip:{client_ip}:{date}", self.daily_per_ip,
                         "llm ip daily quota exceeded"))
        if self.daily_global > 0:
            dims.append((f"llm:quota:global:{date}", self.daily_global,
                         "llm daily quota exceeded"))
        if not dims:
            return

        if self._rdb is not None:
            try:
                keys = [d[0] for d in dims]
                limits = [str(d[1]) for d in dims]
                res = await self._rdb.eval(_QUOTA_CHECK_AND_INCR_LUA, len(keys),
                                           *keys, str(ttl), *limits)
                ok = int(res[0]) if isinstance(res, (list, tuple)) else int(res)
                if not ok:
                    idx = int(res[1]) if isinstance(res, (list, tuple)) and len(res) > 1 else 1
                    raise LLMError(dims[idx - 1][2], status=429, retry_after=ttl)
                return
            except LLMError:
                raise
            except Exception:  # noqa: BLE001 Redis 降级到进程内
                pass

        for key, limit, msg in dims:
            if self._mem.get(key, 0) >= limit:
                raise LLMError(msg, status=429, retry_after=ttl)
        for key, _, _ in dims:
            self._mem[key] = self._mem.get(key, 0) + 1
        if len(self._mem) > self._max_mem_entries:
            self._prune_mem(date)


class LLMGateway:
    def __init__(self, repo, http: httpx.AsyncClient, state: ChannelState | None = None,
                 quota: Quota | None = None, cfg: GatewayConfig | None = None) -> None:
        self._repo = repo
        self._http = http
        self._state = state or ChannelState(None)
        self._quota = quota or Quota(None, 0, 0)
        self._cfg = cfg or GatewayConfig()
        self._sem = asyncio.Semaphore(self._cfg.max_concurrency)
        self._cur_weight: dict[str, int] = {}  # 平滑加权轮询游标（nginx 算法）

    async def complete(self, system: str, user: str, max_tokens: int = 300,
                       client_ip: str | None = None, user_id: str | None = None) -> tuple[str, str]:
        """返回 (content, channel_name)；全部渠道失败抛最后一个 LLMError。

        client_ip/user_id 缺省时从请求上下文（可信代理解析后的 contextvar）读取，透传异步链路。
        """
        if client_ip is None:
            client_ip = current_client_ip() or None
        if user_id is None:
            user_id = current_user_id() or None
        await self._quota.check_and_incr(client_ip, user_id)
        channels = [
            c for c in await self._repo.list_channels("chat")
            if not await self._state.in_cooldown(c.model_db_id)
        ]
        if not channels:
            raise LLMError("no available llm channel")
        tried_ids: set[str] = set()
        last_err: LLMError | None = None
        for ch in self._order(channels):
            if len(tried_ids) >= self._cfg.max_attempts:
                break
            if ch.model_db_id in tried_ids:
                continue
            tried_ids.add(ch.model_db_id)
            try:
                async with self._sem:
                    import time as _t
                    t0 = _t.monotonic()
                    with start_span("llm.complete", kind="client", attributes={
                        "llm.channel": ch.name, "llm.model": ch.model_id,
                        "llm.endpoint": ch.model_db_id,
                    }) as span:
                        text = await complete_once(self._http, ch, system, user, max_tokens)
                        span.set_attribute("llm.channel.selected", ch.model_db_id)
                    _LAT.labels(ch.name).observe(_t.monotonic() - t0)
                _REQS.labels(ch.name, "ok").inc()
                await self._state.reset(ch.model_db_id)
                return text, ch.name
            except LLMError as exc:
                _REQS.labels(ch.name, "fail").inc()
                last_err = exc
                await self._penalize(ch, exc)
        raise last_err or LLMError("all llm channels failed")

    def _order(self, channels: list[Channel]) -> list[Channel]:
        """平滑加权轮询选中队首，其余按权重降序作 fallback 序。"""
        if not channels:
            return channels
        total = sum(c.weight for c in channels)
        best = channels[0]
        for c in channels:
            self._cur_weight[c.model_db_id] = self._cur_weight.get(c.model_db_id, 0) + c.weight
            if self._cur_weight[c.model_db_id] > self._cur_weight[best.model_db_id]:
                best = c
        self._cur_weight[best.model_db_id] -= total
        rest = sorted((c for c in channels if c is not best), key=lambda c: (-c.weight, c.model_db_id))
        return [best, *rest]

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
        """GET {base_url}/models：提前完成 DNS/TCP/TLS 握手入连接池（TTFT 优化）。"""
        for ch in await self._repo.list_channels("chat"):
            try:
                await self._http.get(
                    f"{ch.base_url}/models",
                    headers={"Authorization": f"Bearer {ch.api_key}", "User-Agent": ch.user_agent},
                )
            except Exception:  # noqa: BLE001 预热失败不影响服务
                pass

    async def prewarm_loop(self, interval: float | None = None) -> None:
        while True:
            await self.prewarm()
            await asyncio.sleep(interval or self._cfg.prewarm_interval)
