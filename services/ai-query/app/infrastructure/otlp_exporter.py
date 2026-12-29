"""Zero-dependency OTLP/HTTP JSON span exporter backed by ``httpx.AsyncClient``."""
from __future__ import annotations

import asyncio
import logging
import os
import threading
from collections import deque
from contextlib import suppress
from typing import Any

import httpx

_log = logging.getLogger("ai-query.otlp")

_SPAN_KIND_TO_OTLP: dict[str, int] = {
    "unspecified": 0,
    "internal": 1,
    "server": 2,
    "client": 3,
    "producer": 4,
    "consumer": 5,
}

_STATUS_TO_OTLP: dict[str, int] = {
    "unset": 0,
    "ok": 1,
    "error": 2,
}


def resolve_otlp_traces_url(endpoint: str) -> str:
    """Normalize an OTLP/HTTP endpoint to its ``/v1/traces`` target URL."""
    base = endpoint.strip().rstrip("/")
    if not base:
        return ""
    if base.endswith("/v1/traces"):
        return base
    return f"{base}/v1/traces"


def encode_otlp_value(value: Any) -> dict[str, Any]:
    """Encode a Python attribute value into an OTLP JSON ``AnyValue`` object."""
    if isinstance(value, bool):
        return {"boolValue": value}
    if isinstance(value, int):
        return {"intValue": str(value)}
    if isinstance(value, float):
        return {"doubleValue": value}
    if isinstance(value, str):
        return {"stringValue": value}
    if isinstance(value, (list, tuple)):
        return {"arrayValue": {"values": [encode_otlp_value(item) for item in value]}}
    return {"stringValue": str(value)}


def encode_otlp_attributes(attributes: dict[str, Any] | None) -> list[dict[str, Any]]:
    """Encode a mapping into OTLP JSON ``KeyValue`` entries."""
    if not attributes:
        return []
    return [{"key": str(k), "value": encode_otlp_value(v)} for k, v in attributes.items()]


def build_otlp_span(
    *,
    name: str,
    kind: str,
    trace_id: str,
    span_id: str,
    parent_span_id: str,
    start_unix_ns: int,
    end_unix_ns: int,
    status: str,
    error: str = "",
    attributes: dict[str, Any] | None = None,
    links: list[dict[str, Any]] | None = None,
) -> dict[str, Any]:
    """Build an official OTLP/HTTP JSON span payload."""
    span_obj: dict[str, Any] = {
        "traceId": trace_id,
        "spanId": span_id,
        "name": name,
        "kind": _SPAN_KIND_TO_OTLP.get(kind.lower(), 1),
        "startTimeUnixNano": str(int(start_unix_ns)),
        "endTimeUnixNano": str(max(int(start_unix_ns), int(end_unix_ns))),
        "attributes": encode_otlp_attributes(attributes),
        "status": {"code": _STATUS_TO_OTLP.get(status.lower(), 0)},
    }
    if parent_span_id:
        span_obj["parentSpanId"] = parent_span_id
    if error:
        span_obj["status"]["message"] = error
    if links:
        encoded_links: list[dict[str, Any]] = []
        for link in links:
            entry: dict[str, Any] = {
                "traceId": link["trace_id"],
                "spanId": link["span_id"],
            }
            link_attrs = link.get("attributes")
            if isinstance(link_attrs, dict) and link_attrs:
                entry["attributes"] = encode_otlp_attributes(link_attrs)
            encoded_links.append(entry)
        span_obj["links"] = encoded_links
    return span_obj


def build_otlp_payload(
    spans: list[dict[str, Any]],
    *,
    service_name: str,
    scope_name: str = "ai-query.tracing",
    scope_version: str = "1.0.0",
) -> dict[str, Any]:
    """Wrap encoded spans in the official OTLP/HTTP ``resourceSpans`` envelope."""
    return {
        "resourceSpans": [
            {
                "resource": {
                    "attributes": encode_otlp_attributes({"service.name": service_name}),
                },
                "scopeSpans": [
                    {
                        "scope": {"name": scope_name, "version": scope_version},
                        "spans": spans,
                    }
                ],
            }
        ]
    }


def _env_int(name: str, default: int) -> int:
    raw = os.environ.get(name, "").strip()
    if raw.isdigit() and int(raw) > 0:
        return int(raw)
    return default


def _env_float(name: str, default: float) -> float:
    raw = os.environ.get(name, "").strip()
    if not raw:
        return default
    try:
        val = float(raw)
    except ValueError:
        return default
    return val if val > 0 else default


class OTLPHttpExporter:
    """Bounded, fail-open OTLP/HTTP JSON span exporter with background batch flushing."""

    def __init__(
        self,
        endpoint: str | None = None,
        *,
        service_name: str | None = None,
        max_queue_size: int | None = None,
        batch_size: int = 64,
        flush_interval: float = 1.0,
        timeout: float = 2.0,
        http_client: httpx.AsyncClient | None = None,
    ) -> None:
        raw_endpoint = (
            endpoint if endpoint is not None else os.environ.get("OTEL_EXPORTER_OTLP_ENDPOINT", "")
        )
        self.traces_url = resolve_otlp_traces_url(raw_endpoint)
        self.service_name = (
            service_name
            if service_name is not None
            else (os.environ.get("OTEL_SERVICE_NAME", "").strip() or "ai-query")
        )
        raw_queue_size = (
            max_queue_size if max_queue_size is not None else _env_int("OTEL_SPAN_QUEUE_MAXSIZE", 2048)
        )
        self.max_queue_size = max(1, raw_queue_size)
        self.batch_size = max(1, min(batch_size, self.max_queue_size))
        self.flush_interval = max(0.05, flush_interval)
        self.timeout = max(0.1, timeout)

        self._lock = threading.Lock()
        self._queue: deque[dict[str, Any]] = deque()
        self.dropped_count = 0
        self.exported_count = 0
        self.failed_batches = 0

        self._http = http_client
        self._owns_http = http_client is None
        self._stop_event: asyncio.Event | None = None
        self._wake_event: asyncio.Event | None = None
        self._loop: asyncio.AbstractEventLoop | None = None
        self._task: asyncio.Task[None] | None = None
        self._closed = False

    @classmethod
    def from_env(cls) -> OTLPHttpExporter:
        """Create an exporter configured from ``OTEL_EXPORTER_OTLP_ENDPOINT`` and ``OTEL_SERVICE_NAME``."""
        return cls(
            timeout=_env_float("OTEL_EXPORTER_OTLP_TIMEOUT", 2.0),
            flush_interval=_env_float("OTEL_BSP_SCHEDULE_DELAY", 1.0),
        )

    @property
    def enabled(self) -> bool:
        """Return whether an OTLP Collector endpoint is configured."""
        return bool(self.traces_url)

    @property
    def queue_size(self) -> int:
        """Current number of queued spans awaiting export."""
        with self._lock:
            return len(self._queue)

    def enqueue(self, span_payload: dict[str, Any]) -> bool:
        """Enqueue an encoded span without blocking; drop oldest on overflow."""
        if not self.enabled or self._closed:
            return False
        should_wake = False
        dropped = False
        with self._lock:
            if len(self._queue) >= self.max_queue_size:
                self._queue.popleft()
                self.dropped_count += 1
                dropped = True
            self._queue.append(span_payload)
            if len(self._queue) >= self.batch_size:
                should_wake = True
        if should_wake and self._loop is not None and self._wake_event is not None:
            with suppress(RuntimeError):
                self._loop.call_soon_threadsafe(self._wake_event.set)
        return not dropped

    def _pop_batch(self, limit: int | None = None) -> list[dict[str, Any]]:
        count = self.batch_size if limit is None else max(1, limit)
        batch: list[dict[str, Any]] = []
        with self._lock:
            while self._queue and len(batch) < count:
                batch.append(self._queue.popleft())
        return batch

    def _ensure_http(self) -> httpx.AsyncClient:
        if self._http is None:
            self._http = httpx.AsyncClient(timeout=self.timeout)
            self._owns_http = True
        return self._http

    async def flush_once(self) -> int:
        """Export at most one batch of queued spans; fail-open on HTTP or transport errors."""
        if not self.enabled:
            return 0
        batch = self._pop_batch()
        if not batch:
            return 0
        payload = build_otlp_payload(batch, service_name=self.service_name)
        client = self._ensure_http()
        try:
            resp = await client.post(
                self.traces_url,
                json=payload,
                headers={"Content-Type": "application/json"},
                timeout=self.timeout,
            )
            if 200 <= resp.status_code < 300:
                with self._lock:
                    self.exported_count += len(batch)
                return len(batch)
            with self._lock:
                self.failed_batches += 1
                self.dropped_count += len(batch)
            _log.debug("OTLP export failed with status %s", resp.status_code)
            return 0
        except Exception as exc:  # noqa: BLE001 fail-open telemetry export
            with self._lock:
                self.failed_batches += 1
                self.dropped_count += len(batch)
            _log.debug("OTLP export error: %s", exc)
            return 0

    async def flush_all(self, timeout: float | None = None) -> None:
        """Drain all queued spans in batches up to ``timeout`` seconds."""
        if not self.enabled:
            return
        deadline = asyncio.get_running_loop().time() + timeout if timeout is not None else None
        while self.queue_size > 0:
            if deadline is not None and asyncio.get_running_loop().time() >= deadline:
                break
            await self.flush_once()

    async def _flush_loop(self) -> None:
        assert self._stop_event is not None and self._wake_event is not None
        while not self._stop_event.is_set():
            self._wake_event.clear()
            with suppress(TimeoutError):
                await asyncio.wait_for(self._wake_event.wait(), timeout=self.flush_interval)
            await self.flush_once()

    def start(self) -> None:
        """Start the background flush task on the current event loop when enabled."""
        if not self.enabled or self._task is not None or self._closed:
            return
        self._loop = asyncio.get_running_loop()
        self._stop_event = asyncio.Event()
        self._wake_event = asyncio.Event()
        self._task = self._loop.create_task(self._flush_loop())

    async def shutdown(self, timeout: float = 3.0) -> None:
        """Stop background flushing, drain remaining spans, and close owned HTTP client."""
        if self._closed:
            return
        self._closed = True
        if self._stop_event is not None:
            self._stop_event.set()
        if self._wake_event is not None:
            self._wake_event.set()
        if self._task is not None:
            with suppress(asyncio.CancelledError):
                try:
                    await asyncio.wait_for(self._task, timeout=timeout)
                except TimeoutError:
                    self._task.cancel()
                    with suppress(asyncio.CancelledError):
                        await self._task
            self._task = None
        if self.enabled:
            await self.flush_all(timeout=timeout)
        if self._owns_http and self._http is not None:
            with suppress(Exception):
                await self._http.aclose()
            self._http = None


_active_exporter: OTLPHttpExporter | None = None


def get_otlp_exporter() -> OTLPHttpExporter | None:
    """Return the active process-wide OTLP exporter, if configured."""
    return _active_exporter


def set_otlp_exporter(exporter: OTLPHttpExporter | None) -> OTLPHttpExporter | None:
    """Install or clear the active process-wide OTLP exporter and return the previous one."""
    global _active_exporter
    prev = _active_exporter
    _active_exporter = exporter
    return prev
