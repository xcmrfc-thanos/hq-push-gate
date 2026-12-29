"""Unit tests for LLM settings, transport, weighted selector, circuit breaker, and daily quota."""
from __future__ import annotations

import asyncio
import json

import httpx
import pytest

from app.infrastructure.llm import DEFAULT_USER_AGENT, Channel, LLMError, Settings, complete_once
from app.infrastructure.llm_gateway import (
    CircuitBreakerState,
    DailyQuotaLimiter,
    GatewayConfig,
    LLMGateway,
    WeightedRoundRobinSelector,
)
from app.infrastructure.tracing import normalize_trace_id, start_span, user_ip_scope
from app.tests.conftest import FakeRedis, run


def _ch(db_id: str, weight: int = 1, host: str = "up.test") -> Channel:
    return Channel(
        model_db_id=db_id,
        name=f"ch{db_id}",
        base_url=f"https://{host}",
        api_key="k-test",
        model_id="m-test",
        weight=weight,
    )


def _ok(content: str = '{"type":"UNKNOWN"}') -> httpx.Response:
    return httpx.Response(200, json={"choices": [{"message": {"content": content}}]})


class FakeRepo:
    def __init__(self, channels: list[Channel]) -> None:
        self.channels = channels

    async def list_channels(self, model_type: str = "chat") -> list[Channel]:
        return list(self.channels)


def _gw(channels: list[Channel], handler, quota: DailyQuotaLimiter | None = None) -> LLMGateway:
    http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
    return LLMGateway(
        FakeRepo(channels), http, CircuitBreakerState(None), quota or DailyQuotaLimiter(), GatewayConfig()
    )


def test_settings_env_only_and_default_user_agent():
    assert DEFAULT_USER_AGENT == "hq-push-gate/1.0.0"
    cfg = Settings.from_env(
        {
            "LLM_BASE_URL": "https://api.example/v1/",
            "LLM_API_KEY": "k",
            "LLM_MODEL": "m",
            "LLM_PROVIDER": "ark",
            "LLM_THINKING": "false",
        }
    )
    assert cfg.base_url == "https://api.example/v1"
    assert cfg.thinking is False
    assert cfg.user_agent == "hq-push-gate/1.0.0"


def test_selector_smooth_weighted_rr_and_prunes_stale_ids():
    sel = WeightedRoundRobinSelector()
    chs = [_ch("1", weight=2, host="a.test"), _ch("2", weight=1, host="b.test")]
    seen = [sel.select_order(chs)[0].model_db_id for _ in range(6)]
    assert seen == ["1", "2", "1", "1", "2", "1"]

    sel.select_order([_ch("2", weight=1)])
    assert "1" not in sel._cur_weight


def test_circuit_breaker_ttl_and_prune():
    async def case() -> None:
        state = CircuitBreakerState(None, fail_window_ttl_s=1)
        assert await state.fail_count_incr("1") == 1
        assert await state.fail_count_incr("1") == 2
        await state.cooldown("7", 0.01)
        assert await state.in_cooldown("7") is True
        await asyncio.sleep(0.03)
        assert await state.in_cooldown("7") is False
        state.prune_channels({"2"})
        assert "llm:ch:1:fail" not in state._mem

    run(case())


def test_complete_once_wraps_transport_error_as_llm_error():
    async def case() -> None:
        async def handler(request: httpx.Request) -> httpx.Response:
            raise httpx.ConnectError("connection refused", request=request)

        http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        with pytest.raises(LLMError):
            await complete_once(http, _ch("1", host="a.test"), "sys", "user")
        await http.aclose()

    run(case())


def test_gateway_failover_transport_bad_json_and_auth():
    async def case() -> None:
        async def handler(request: httpx.Request) -> httpx.Response:
            if request.url.host == "a.test":
                raise httpx.ReadTimeout("timeout", request=request)
            return _ok()

        gw = _gw([_ch("1", host="a.test"), _ch("2", host="b.test")], handler)
        text, name = await gw.complete("sys", "user")
        assert text.startswith("{") and name == "ch2"

        async def bad_json(request: httpx.Request) -> httpx.Response:
            if request.url.host == "a.test":
                return httpx.Response(200, content=b"not-json")
            return _ok()

        gw2 = _gw([_ch("1", host="a.test"), _ch("2", host="b.test")], bad_json)
        _, name2 = await gw2.complete("sys", "user")
        assert name2 == "ch2"

        async def auth_fail(request: httpx.Request) -> httpx.Response:
            return httpx.Response(401, text="bad key") if request.url.host == "a.test" else _ok()

        gw3 = _gw([_ch("1", host="a.test"), _ch("2", host="b.test")], auth_fail)
        await gw3.complete("sys", "user")
        assert await gw3._state.in_cooldown("1") is True

        # Subsequent request skips cooled-down channel
        _, name3 = await gw3.complete("sys", "user")
        assert name3 == "ch2"

    run(case())


def test_all_channels_fail_and_no_channel_raise():
    async def case() -> None:
        gw_empty = _gw([], lambda _req: _ok())
        with pytest.raises(LLMError):
            await gw_empty.complete("sys", "user")

        gw_down = _gw([_ch("1", host="a.test"), _ch("2", host="b.test")], lambda _req: httpx.Response(500))
        with pytest.raises(LLMError):
            await gw_down.complete("sys", "user")

    run(case())


def test_complete_once_propagates_pure_traceparent_only():
    async def case() -> None:
        captured: dict = {}

        async def handler(request: httpx.Request) -> httpx.Response:
            captured["headers"] = dict(request.headers)
            return _ok("ok")

        http = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        ch = _ch("1")
        ch.thinking = False
        with user_ip_scope("user-1", "203.0.113.7"), start_span("req", trace_id="abc123"):
            content = await complete_once(http, ch, "sys", "user", max_tokens=99)
        await http.aclose()
        assert content == "ok"
        hdrs = captured["headers"]
        assert "x-trace-id" not in hdrs
        assert hdrs["traceparent"].startswith("00-" + normalize_trace_id("abc123") + "-")

    run(case())


def test_ark_payload_and_quota_isolation_and_pruning():
    async def case() -> None:
        captured: dict = {}

        async def handler(request: httpx.Request) -> httpx.Response:
            captured["json"] = json.loads(request.content.decode())
            return _ok()

        ch = _ch("1")
        ch.thinking = False
        gw = _gw([ch], handler, DailyQuotaLimiter(None, daily_global=10, daily_per_ip=1, daily_per_user=1))
        await gw.complete("sys", "user", max_tokens=99, client_ip="1.1.1.1", user_id="u1")
        assert captured["json"]["thinking"] == {"type": "disabled"}
        with pytest.raises(LLMError) as ei:
            await gw.complete("sys", "user", client_ip="2.2.2.2", user_id="u1")
        assert ei.value.status == 429 and ei.value.retry_after > 0
        assert [v for k, v in gw._quota._mem.items() if k.startswith("llm:quota:global:")] == [1]

        # IP exhaustion does not consume global quota
        ip_q = DailyQuotaLimiter(None, daily_global=10, daily_per_ip=1, daily_per_user=0)
        await ip_q.check_and_incr("1.1.1.1", None)
        with pytest.raises(LLMError):
            await ip_q.check_and_incr("1.1.1.1", None)
        assert [v for k, v in ip_q._mem.items() if k.startswith("llm:quota:global:")] == [1]

        # Stale date entries pruned on switch
        stale_q = DailyQuotaLimiter(None, daily_global=10)
        stale_q._mem["llm:quota:global:19990101"] = 5
        await stale_q.check_and_incr("2.2.2.2", None)
        assert all(not k.endswith(":19990101") for k in stale_q._mem)

        # Redis Lua checks user -> ip -> global atomically
        r = FakeRedis()
        lq = DailyQuotaLimiter(r, daily_global=100, daily_per_ip=10, daily_per_user=2)
        await lq.check_and_incr("1.2.3.4", "u1")
        assert r.eval_calls[0][1] == 3

        capped = DailyQuotaLimiter(None, daily_per_user=100, max_mem_entries=5)
        for i in range(12):
            await capped.check_and_incr(None, f"user-{i}")
        assert len(capped._mem) <= 5

    run(case())
