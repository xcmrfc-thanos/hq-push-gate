"""Unit tests for ClickHouseCircuit state transitions and transient retry/backoff."""
from __future__ import annotations

import asyncio

import httpx
import pytest

from app.domain.condition import parse_condition
from app.infrastructure.clickhouse import (
    CircuitState,
    ClickHouseCircuit,
    ClickHouseCircuitOpenError,
    ClickHouseHTTPStatusError,
    ClickHouseReader,
)
from app.tests.conftest import run


class FakeClock:
    def __init__(self, now: float = 0.0) -> None:
        self.now = now

    def __call__(self) -> float:
        return self.now

    def advance(self, seconds: float) -> None:
        self.now += seconds


def test_circuit_open_half_open_close_recovery():
    clock = FakeClock(100.0)
    circuit = ClickHouseCircuit(failure_threshold=2, cooldown_seconds=10.0, clock=clock)

    assert circuit.state is CircuitState.CLOSED
    assert circuit.allow_request() is True
    circuit.record_failure()
    assert circuit.state is CircuitState.CLOSED
    assert circuit.failure_count == 1

    circuit.record_failure()
    assert circuit.state is CircuitState.OPEN
    assert circuit.allow_request() is False

    clock.advance(9.9)
    assert circuit.state is CircuitState.OPEN
    assert circuit.allow_request() is False

    clock.advance(0.2)
    assert circuit.state is CircuitState.HALF_OPEN
    assert circuit.allow_request() is True
    # Only one probe allowed while HALF_OPEN probe is in flight.
    assert circuit.allow_request() is False

    # Failed probe re-opens the circuit immediately.
    circuit.record_failure()
    assert circuit.state is CircuitState.OPEN
    assert circuit.allow_request() is False

    clock.advance(10.0)
    assert circuit.allow_request() is True
    assert circuit.state is CircuitState.HALF_OPEN
    circuit.record_success()
    assert circuit.state is CircuitState.CLOSED
    assert circuit.failure_count == 0
    assert circuit.allow_request() is True


def test_reader_retries_transient_503_and_succeeds():
    attempts = 0
    sleeps: list[float] = []

    async def fake_sleep(delay: float) -> None:
        sleeps.append(delay)

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        if attempts < 3:
            return httpx.Response(503, text="temporarily unavailable")
        return httpx.Response(
            200,
            json={
                "data": [
                    {
                        "symbol": "600519",
                        "last_price": "1500.0",
                        "pre_close": "1450.0",
                        "volume": "1000",
                    }
                ]
            },
        )

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        circuit = ClickHouseCircuit(failure_threshold=2, cooldown_seconds=5.0)
        reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=client,
            circuit=circuit,
            max_retries=2,
            backoff_base=0.1,
            sleep=fake_sleep,
        )
        rows = await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        await client.aclose()
        assert len(rows) == 1 and rows[0]["symbol"] == "600519"
        assert attempts == 3
        assert sleeps == [0.1, 0.2]
        assert circuit.state is CircuitState.CLOSED
        assert circuit.failure_count == 0

    run(case())


def test_reader_retries_connect_errors_but_does_not_retry_read_timeout():
    attempts = 0

    async def fake_sleep(_delay: float) -> None:
        return None

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            raise httpx.ConnectTimeout("connect timed out")
        if attempts == 2:
            raise httpx.ConnectError("connection refused")
        return httpx.Response(200, json={"data": []})

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=client,
            max_retries=2,
            backoff_base=0.01,
            sleep=fake_sleep,
        )
        rows = await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        await client.aclose()
        assert rows == []
        assert attempts == 3

        # ReadTimeout must NOT be retried (attempts == 1) and must record a circuit failure.
        rt_attempts = 0

        async def read_timeout_handler(request: httpx.Request) -> httpx.Response:
            nonlocal rt_attempts
            rt_attempts += 1
            raise httpx.ReadTimeout("read timed out")

        rt_client = httpx.AsyncClient(transport=httpx.MockTransport(read_timeout_handler))
        rt_circuit = ClickHouseCircuit(failure_threshold=2, cooldown_seconds=10.0)
        rt_reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=rt_client,
            circuit=rt_circuit,
            max_retries=3,
            backoff_base=0.01,
            sleep=fake_sleep,
        )
        with pytest.raises(httpx.ReadTimeout):
            await rt_reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        await rt_client.aclose()
        assert rt_attempts == 1
        assert rt_circuit.failure_count == 1

    run(case())


def test_half_open_probe_released_on_cancelled_error():
    async def case() -> None:
        clock = FakeClock(0.0)
        circuit = ClickHouseCircuit(failure_threshold=1, cooldown_seconds=10.0, clock=clock)
        circuit.record_failure()
        assert circuit.state is CircuitState.OPEN
        clock.advance(10.0)
        assert circuit.state is CircuitState.HALF_OPEN

        started = asyncio.Event()

        async def slow_handler(request: httpx.Request) -> httpx.Response:
            started.set()
            await asyncio.sleep(10.0)
            return httpx.Response(200, json={"data": []})

        client = httpx.AsyncClient(transport=httpx.MockTransport(slow_handler))
        reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=client,
            circuit=circuit,
            max_retries=1,
        )
        task = asyncio.create_task(reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10})))
        await started.wait()
        # While probe is in flight, a second request is blocked.
        assert circuit.allow_request() is False
        task.cancel()
        with pytest.raises(asyncio.CancelledError):
            await task
        # After CancelledError, HALF_OPEN probe slot MUST be released (no deadlock).
        assert circuit.state is CircuitState.HALF_OPEN
        assert circuit.allow_request() is True
        await client.aclose()

    run(case())


def test_reader_4xx_fast_fails_without_retry_or_circuit_trip():
    attempts = 0

    async def fake_sleep(_delay: float) -> None:
        raise AssertionError("4xx must not sleep/retry")

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        return httpx.Response(400, text="syntax error")

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        clock = FakeClock(0.0)
        circuit = ClickHouseCircuit(failure_threshold=1, cooldown_seconds=10.0, clock=clock)
        reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=client,
            circuit=circuit,
            max_retries=3,
            sleep=fake_sleep,
        )
        for _ in range(3):
            with pytest.raises(ClickHouseHTTPStatusError) as exc_info:
                await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
            assert exc_info.value.status_code == 400
            assert exc_info.value.is_transient is False
        assert attempts == 3
        assert circuit.state is CircuitState.CLOSED
        assert circuit.failure_count == 0

        # 4xx during HALF_OPEN releases the probe slot without tripping back to OPEN.
        circuit.record_failure()
        assert circuit.state is CircuitState.OPEN
        clock.advance(10.0)
        assert circuit.state is CircuitState.HALF_OPEN
        with pytest.raises(ClickHouseHTTPStatusError):
            await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        assert circuit.state is CircuitState.HALF_OPEN
        assert circuit.allow_request() is True
        await client.aclose()

    run(case())


def test_reader_exhaustion_trips_circuit_and_fast_fails_open():
    attempts = 0

    async def fake_sleep(_delay: float) -> None:
        return None

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        return httpx.Response(502, text="bad gateway")

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        clock = FakeClock(0.0)
        circuit = ClickHouseCircuit(failure_threshold=1, cooldown_seconds=15.0, clock=clock)
        reader = ClickHouseReader(
            base_url="http://ck.test:8123",
            user="u",
            password="p",
            http_client=client,
            circuit=circuit,
            max_retries=2,
            backoff_base=0.01,
            sleep=fake_sleep,
        )
        with pytest.raises(ClickHouseHTTPStatusError) as exc_info:
            await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        assert exc_info.value.status_code == 502
        assert attempts == 3
        assert circuit.state is CircuitState.OPEN

        # Next call fast-fails immediately without sending an HTTP request.
        with pytest.raises(ClickHouseCircuitOpenError):
            await reader.screen(parse_condition({"type": "PRICE_ABOVE", "threshold": 10}))
        assert attempts == 3
        await client.aclose()

    run(case())
