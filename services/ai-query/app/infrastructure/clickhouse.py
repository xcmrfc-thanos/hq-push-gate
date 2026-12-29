"""Async ClickHouse HTTP client with circuit breaker, retry/backoff, and query guards."""
from __future__ import annotations

import asyncio
import base64
import datetime as _dt
import functools
import hashlib
import json
import os
import time
from collections.abc import Awaitable, Callable
from enum import StrEnum
from typing import Any, ParamSpec, TypeVar

import httpx

from ..domain.condition import (
    ConditionNode,
    ScreenFilters,
    has_amplitude_condition,
    has_indicator_condition,
    to_json,
)
from ..domain.hit_reason import DEFAULT_HIT_REASON_FORMATTER, HitReasonFormatter
from .ck_compiler import (
    DEFAULT_LOOKBACK_DAYS,
    INDICATOR_LOOKBACK_DAYS,
    MARKET_WHITELIST,
    SORT_WHITELIST,
    ClickHouseSQLCompiler,
    FrequencySQLCompiler,
)

__all__ = [
    "CircuitState",
    "ClickHouseCircuit",
    "ClickHouseCircuitOpenError",
    "ClickHouseHTTPStatusError",
    "ClickHouseReader",
    "DEFAULT_LOOKBACK_DAYS",
    "MARKET_WHITELIST",
    "SORT_WHITELIST",
    "with_ck_retry",
]

P = ParamSpec("P")
T = TypeVar("T")

_CST = _dt.timezone(_dt.timedelta(hours=8))
_FREQ_CACHE_TTL_SECONDS = 900
_DEFAULT_MAX_EXECUTION_TIME = 7
_DEFAULT_MAX_MEMORY_USAGE = 2_147_483_648


class CircuitState(StrEnum):
    """Lifecycle states of the ClickHouse client circuit breaker."""

    CLOSED = "closed"
    OPEN = "open"
    HALF_OPEN = "half_open"


class ClickHouseCircuitOpenError(RuntimeError):
    """Raised when a ClickHouse call is fast-failed because the circuit is open."""


class ClickHouseHTTPStatusError(RuntimeError):
    """HTTP status error returned by ClickHouse."""

    def __init__(self, status_code: int, body: str) -> None:
        self.status_code = status_code
        self.body = body
        super().__init__(f"clickhouse {status_code}: {body}")

    @property
    def is_transient(self) -> bool:
        """Return True for retryable 5xx server failures."""
        return 500 <= self.status_code < 600


class ClickHouseCircuit:
    """Closed/Open/HalfOpen circuit breaker with threshold and cooldown recovery."""

    def __init__(
        self,
        failure_threshold: int = 5,
        cooldown_seconds: float = 30.0,
        clock: Callable[[], float] = time.monotonic,
    ) -> None:
        self.failure_threshold = max(1, int(failure_threshold))
        self.cooldown_seconds = max(0.0, float(cooldown_seconds))
        self._clock = clock
        self._state = CircuitState.CLOSED
        self._failure_count = 0
        self._opened_at: float | None = None
        self._half_open_in_flight = False

    def _maybe_transition_to_half_open(self) -> None:
        if (
            self._state is CircuitState.OPEN
            and self._opened_at is not None
            and (self._clock() - self._opened_at) >= self.cooldown_seconds
        ):
            self._state = CircuitState.HALF_OPEN
            self._half_open_in_flight = False

    @property
    def state(self) -> CircuitState:
        """Return the effective circuit state after checking cooldown expiry."""
        self._maybe_transition_to_half_open()
        return self._state

    @property
    def failure_count(self) -> int:
        """Current consecutive transient failure count in the CLOSED state."""
        return self._failure_count

    def allow_request(self) -> bool:
        """Check whether an outgoing request is permitted under the current state."""
        state = self.state
        if state is CircuitState.CLOSED:
            return True
        if state is CircuitState.OPEN:
            return False
        if not self._half_open_in_flight:
            self._half_open_in_flight = True
            return True
        return False

    def record_success(self) -> None:
        """Reset failure tracking and close the circuit."""
        self._state = CircuitState.CLOSED
        self._failure_count = 0
        self._opened_at = None
        self._half_open_in_flight = False

    def record_failure(self) -> None:
        """Record a transient failure, opening the circuit at threshold or in HALF_OPEN."""
        self._half_open_in_flight = False
        if self._state is CircuitState.HALF_OPEN:
            self._state = CircuitState.OPEN
            self._opened_at = self._clock()
            return
        self._failure_count += 1
        if self._failure_count >= self.failure_threshold:
            self._state = CircuitState.OPEN
            self._opened_at = self._clock()

    def release_probe(self) -> None:
        """Release a HALF_OPEN probe slot without tripping on non-transient/cancelled calls."""
        if self._state is CircuitState.HALF_OPEN:
            self._half_open_in_flight = False


def with_ck_retry(
    fn: Callable[P, Awaitable[T]],
) -> Callable[P, Awaitable[T]]:
    """Retry transient 5xx/connect failures with exponential backoff and circuit guard.

    ``httpx.ReadTimeout`` is intentionally NOT retried (prevents timeout amplification).
    ``BaseException`` (including ``asyncio.CancelledError``) always releases a HALF_OPEN probe.
    """

    @functools.wraps(fn)
    async def wrapper(self: ClickHouseReader, *args: P.args, **kwargs: P.kwargs) -> T:
        if not self.circuit.allow_request():
            raise ClickHouseCircuitOpenError("clickhouse circuit open")
        settled = False
        attempt = 0
        try:
            while True:
                try:
                    result = await fn(self, *args, **kwargs)
                except ClickHouseHTTPStatusError as exc:
                    if not exc.is_transient:
                        self.circuit.release_probe()
                        settled = True
                        raise
                    if attempt >= self.max_retries:
                        self.circuit.record_failure()
                        settled = True
                        raise
                except httpx.ReadTimeout:
                    self.circuit.record_failure()
                    settled = True
                    raise
                except (httpx.TimeoutException, httpx.TransportError):
                    if attempt >= self.max_retries:
                        self.circuit.record_failure()
                        settled = True
                        raise
                except BaseException:
                    self.circuit.release_probe()
                    settled = True
                    raise
                else:
                    self.circuit.record_success()
                    settled = True
                    return result
                delay = self.backoff_base * (2**attempt)
                attempt += 1
                if delay > 0:
                    await self._sleep(delay)
        finally:
            if not settled:
                self.circuit.release_probe()

    return wrapper  # type: ignore[return-value]


def _basic_auth_header(user: str, password: str) -> str:
    token = base64.b64encode(f"{user}:{password}".encode()).decode("ascii")
    return f"Basic {token}"


def _freq_cache_key(
    market: str,
    days: int,
    cond: ConditionNode,
    filters: ScreenFilters | None,
    allowed_symbols: list[str] | None,
) -> str:
    today = _dt.datetime.now(_CST).strftime("%Y%m%d")
    cond_part = to_json(cond)
    if filters is not None and not filters.is_empty():
        filter_part = filters.model_dump_json(exclude_none=True)
    elif allowed_symbols is not None:
        filter_part = "syms:" + ",".join(sorted(allowed_symbols))
    else:
        filter_part = ""
    digest = hashlib.sha256(f"{cond_part}|{filter_part}".encode()).hexdigest()
    return f"aifreq:v2:{today}:{market}:{days}:{digest}"


class ClickHouseReader:
    """Native async ClickHouse reader backed by ``httpx.AsyncClient``."""

    def __init__(
        self,
        base_url: str | None = None,
        user: str | None = None,
        password: str | None = None,
        timeout: float = 8.0,
        lookback_days: int | None = None,
        http_client: httpx.AsyncClient | None = None,
        formatter: HitReasonFormatter | None = None,
        circuit: ClickHouseCircuit | None = None,
        max_retries: int = 2,
        backoff_base: float = 0.05,
        sleep: Callable[[float], Awaitable[None]] = asyncio.sleep,
        rdb: Any = None,
        max_execution_time: int = _DEFAULT_MAX_EXECUTION_TIME,
        max_memory_usage: int | None = None,
    ) -> None:
        self.base = (base_url or os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004")).rstrip("/")
        self.user = user if user is not None else os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
        self.password = password if password is not None else os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
        if lookback_days is None:
            raw = os.environ.get("HQ_AI_SCREEN_LOOKBACK_DAYS", str(DEFAULT_LOOKBACK_DAYS)).strip()
            lookback_days = int(raw) if raw.isdigit() else DEFAULT_LOOKBACK_DAYS
        self.lookback_days = max(0, lookback_days)
        self.max_execution_time = max(1, int(max_execution_time))
        if max_memory_usage is None:
            raw_mem = os.environ.get("HQ_CLICKHOUSE_MAX_MEMORY_USAGE", str(_DEFAULT_MAX_MEMORY_USAGE)).strip()
            max_memory_usage = int(raw_mem) if raw_mem.isdigit() else _DEFAULT_MAX_MEMORY_USAGE
        self.max_memory_usage = max(64_000_000, int(max_memory_usage))
        self.circuit = circuit if circuit is not None else ClickHouseCircuit()
        self.max_retries = max(0, int(max_retries))
        self.backoff_base = max(0.0, float(backoff_base))
        self._sleep = sleep
        self._rdb = rdb
        self._sql_compiler = ClickHouseSQLCompiler(lookback_days=self.lookback_days)
        self._freq_compiler = FrequencySQLCompiler()
        self._formatter = formatter or DEFAULT_HIT_REASON_FORMATTER
        if http_client is not None:
            self._http = http_client
            self._owns_http = False
        else:
            self._http = httpx.AsyncClient(
                timeout=httpx.Timeout(timeout, connect=2.0),
                limits=httpx.Limits(max_connections=32, max_keepalive_connections=16, keepalive_expiry=60.0),
            )
            self._owns_http = True

    def build_sql(
        self,
        cond: ConditionNode,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        now_ms: int | None = None,
        allowed_symbols: list[str] | None = None,
    ) -> tuple[str, dict[str, str]]:
        """Compile a parameterized live screening query."""
        return self._sql_compiler.compile_query(
            cond,
            market=market,
            limit=limit,
            sort_by=sort_by,
            now_ms=now_ms,
            allowed_symbols=allowed_symbols,
        )

    @with_ck_retry
    async def _post_query(self, sql: str, params: dict[str, str]) -> list[dict[str, Any]]:
        """Execute a parameterized query over multipart/form-data with execution/memory guards."""
        form = {"query": sql, **{f"param_{k}": v for k, v in params.items()}}
        resp = await self._http.post(
            f"{self.base}/",
            params={
                "max_execution_time": str(self.max_execution_time),
                "max_memory_usage": str(self.max_memory_usage),
            },
            files={k: (None, v) for k, v in form.items()},
            headers={"Authorization": _basic_auth_header(self.user, self.password)},
        )
        if resp.status_code != 200:
            raise ClickHouseHTTPStatusError(resp.status_code, resp.text[:200])
        data = resp.json().get("data", [])
        return list(data) if isinstance(data, list) else []

    async def screen(
        self,
        cond: ConditionNode,
        market: str = "A_SHARE",
        limit: int = 50,
        sort_by: str = "pct_desc",
        allowed_symbols: list[str] | None = None,
    ) -> list[dict[str, Any]]:
        """Run a live stock screen and attach formatted hit reasons to each row."""
        if allowed_symbols is not None and len(allowed_symbols) == 0:
            return []
        sql, params = self.build_sql(
            cond,
            market=market,
            limit=limit,
            sort_by=sort_by,
            allowed_symbols=allowed_symbols,
        )
        rows = await self._post_query(sql, params)
        out: list[dict[str, Any]] = []
        for r in rows:
            last_price = float(r["last_price"])
            pre_close = float(r["pre_close"])
            pct = round((last_price - pre_close) / pre_close * 100, 2) if pre_close > 0 else 0.0
            row: dict[str, Any] = {
                "symbol": str(r["symbol"]),
                "last": last_price,
                "pct": pct,
                "volume": float(r["volume"]),
                "amount": float(r.get("amount", 0.0)),
                "amplitude": float(r.get("amplitude", 0.0) or 0.0),
                "rsi14": float(r.get("rsi14", 0.0) or 0.0),
                "vol_ratio_5d": float(r.get("vol_ratio_5d", 0.0) or 0.0),
                "consec_up_days": int(float(r.get("consec_up_days", 0) or 0)),
                "consec_down_days": int(float(r.get("consec_down_days", 0) or 0)),
                "ma5": float(r.get("ma5", 0.0) or 0.0),
                "ma20": float(r.get("ma20", 0.0) or 0.0),
                "ma60": float(r.get("ma60", 0.0) or 0.0),
            }
            row["hit_reason"] = self._formatter.format(cond, row)
            out.append(row)
        return out

    async def preview_frequency(
        self,
        cond: ConditionNode,
        market: str = "A_SHARE",
        days: int = 30,
        allowed_symbols: list[str] | None = None,
        filters: ScreenFilters | None = None,
    ) -> dict[str, Any]:
        """Compute daily hit-count statistics over recent trading days (with 15m Redis cache)."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        clamped_days = max(1, min(int(days), 120))
        notes: list[str] = []
        if not has_indicator_condition(cond):
            notes.append(
                f"纯实时行情条件按近 {clamped_days} 个交易日日频数据近似估算，实际命中以实时快照为准"
            )
        if has_amplitude_condition(cond):
            notes.append(
                "振幅条件（AMPLITUDE_ABOVE）在日频频次预览中以 |pct_chg| 作为下界近似估算"
            )
        note = "；".join(notes) if notes else None

        if allowed_symbols is not None and len(allowed_symbols) == 0:
            empty: dict[str, Any] = {
                "days": clamped_days,
                "avg_daily": 0.0,
                "max_daily": 0,
                "min_daily": 0,
                "recent": [],
            }
            if note:
                empty["note"] = note
            return empty

        ckey = _freq_cache_key(market, clamped_days, cond, filters, allowed_symbols)
        if self._rdb is not None:
            try:
                cached_raw = await self._rdb.get(ckey)
                if cached_raw:
                    parsed = json.loads(cached_raw)
                    if isinstance(parsed, dict):
                        return parsed
            except Exception:  # noqa: BLE001 cache miss/error degrades to live CK query
                pass

        sql, params = self._freq_compiler.compile_query(
            cond,
            market=market,
            days=clamped_days,
            allowed_symbols=allowed_symbols,
        )
        rows = await self._post_query(sql, params)
        recent = [
            {"date": str(r.get("date", "")), "hits": int(float(r.get("hits", 0) or 0))}
            for r in rows
        ]
        recent.sort(key=lambda x: x["date"])
        hits_list = [x["hits"] for x in recent]
        total = sum(hits_list)
        result: dict[str, Any] = {
            "days": clamped_days,
            "avg_daily": round(total / len(hits_list), 2) if hits_list else 0.0,
            "max_daily": max(hits_list) if hits_list else 0,
            "min_daily": min(hits_list) if hits_list else 0,
            "recent": recent,
        }
        if note:
            result["note"] = note

        if self._rdb is not None:
            try:
                await self._rdb.set(ckey, json.dumps(result, ensure_ascii=False), ex=_FREQ_CACHE_TTL_SECONDS)
            except Exception:  # noqa: BLE001
                pass
        return result

    async def fetch_latest_indicators(
        self, lookback_days: int = INDICATOR_LOOKBACK_DAYS
    ) -> dict[tuple[str, str], dict[str, Any]]:
        """Batch-fetch latest ``stock_daily_indicator`` per ``(market, symbol)`` in 1 query."""
        sql = """
WITH argMax(
  (close, ma5, ma10, ma20, ma60, ma_bull, macd_cross, rsi14, vol_ratio_5d,
   is_new_high_20d, is_new_high_60d, consec_up_days, consec_down_days),
  (date, ingest_version)
) AS _ind
SELECT market,
       symbol,
       _ind.1 AS close,
       _ind.2 AS ma5,
       _ind.3 AS ma10,
       _ind.4 AS ma20,
       _ind.5 AS ma60,
       _ind.6 AS ma_bull,
       _ind.7 AS macd_cross,
       _ind.8 AS rsi14,
       _ind.9 AS vol_ratio_5d,
       _ind.10 AS is_new_high_20d,
       _ind.11 AS is_new_high_60d,
       _ind.12 AS consec_up_days,
       _ind.13 AS consec_down_days
FROM stock_daily_indicator
WHERE date >= today() - {ind_days:UInt16}
GROUP BY market, symbol
FORMAT JSON
"""
        rows = await self._post_query(sql, {"ind_days": str(max(1, int(lookback_days)))})
        out: dict[tuple[str, str], dict[str, Any]] = {}
        for r in rows:
            mkt = str(r.get("market", ""))
            sym = str(r.get("symbol", ""))
            if not mkt or not sym:
                continue
            out[(mkt, sym)] = {
                "ind_close": float(r.get("close", 0.0) or 0.0),
                "ma5": float(r.get("ma5", 0.0) or 0.0),
                "ma10": float(r.get("ma10", 0.0) or 0.0),
                "ma20": float(r.get("ma20", 0.0) or 0.0),
                "ma60": float(r.get("ma60", 0.0) or 0.0),
                "ma_bull": int(float(r.get("ma_bull", 0) or 0)),
                "macd_cross": int(float(r.get("macd_cross", 0) or 0)),
                "rsi14": float(r.get("rsi14", 0.0) or 0.0),
                "vol_ratio_5d": float(r.get("vol_ratio_5d", 0.0) or 0.0),
                "is_new_high_20d": int(float(r.get("is_new_high_20d", 0) or 0)),
                "is_new_high_60d": int(float(r.get("is_new_high_60d", 0) or 0)),
                "consec_up_days": int(float(r.get("consec_up_days", 0) or 0)),
                "consec_down_days": int(float(r.get("consec_down_days", 0) or 0)),
            }
        return out

    async def fetch_score_history(
        self, market: str, symbol: str, days: int = 30
    ) -> list[dict[str, Any]]:
        """Fetch deduplicated daily 4D score history for ``(market, symbol)`` from ClickHouse."""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        clamped_days = max(1, min(int(days), 120))
        sql = """
WITH argMax(
  (total_score, fundamental_score, capital_score, news_score, behavior_score),
  ingest_version
) AS _sc
SELECT toString(date) AS trade_date,
       _sc.1 AS total_score,
       _sc.2 AS fundamental_score,
       _sc.3 AS capital_score,
       _sc.4 AS news_score,
       _sc.5 AS behavior_score
FROM stock_daily_score
WHERE market = {mkt:String}
  AND symbol = {sym:String}
  AND date >= today() - {lookback:UInt16}
GROUP BY date
ORDER BY date DESC
LIMIT {lim:UInt32}
FORMAT JSON
"""
        rows = await self._post_query(
            sql,
            {
                "mkt": market,
                "sym": symbol,
                "lookback": str(max(clamped_days * 2, clamped_days + 14)),
                "lim": str(clamped_days),
            },
        )
        history = [
            {
                "trade_date": str(r.get("trade_date", "")),
                "total_score": round(float(r.get("total_score", 0.0) or 0.0), 2),
                "fundamental_score": round(float(r.get("fundamental_score", 0.0) or 0.0), 2),
                "capital_score": round(float(r.get("capital_score", 0.0) or 0.0), 2),
                "news_score": round(float(r.get("news_score", 0.0) or 0.0), 2),
                "behavior_score": round(float(r.get("behavior_score", 0.0) or 0.0), 2),
            }
            for r in rows
        ]
        history.sort(key=lambda x: x["trade_date"])
        return history

    async def ping(self) -> bool:
        """Check ClickHouse HTTP liveness with a bounded GET /ping."""
        resp = await self._http.get(f"{self.base}/ping")
        return resp.status_code == 200

    async def aclose(self) -> None:
        """Release the underlying async HTTP client if owned by this instance."""
        if not self._owns_http:
            return
        try:
            await self._http.aclose()
        except Exception:  # noqa: BLE001
            pass
