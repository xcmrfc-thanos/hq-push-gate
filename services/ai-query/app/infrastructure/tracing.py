"""Pure W3C traceparent context and OpenTelemetry-compatible span primitives for ai-query."""
from __future__ import annotations

import json
import logging
import secrets
import time
from collections.abc import Iterator
from contextlib import contextmanager
from contextvars import ContextVar, Token
from dataclasses import dataclass, field
from typing import Any

from .otlp_exporter import (
    OTLPHttpExporter,
    build_otlp_payload,
    build_otlp_span,
    get_otlp_exporter,
    resolve_otlp_traces_url,
    set_otlp_exporter,
)

__all__ = [
    "OTLPHttpExporter",
    "Span",
    "SpanLink",
    "build_otlp_payload",
    "build_otlp_span",
    "current_client_ip",
    "current_span_id",
    "current_trace_id",
    "current_traceparent",
    "current_user_id",
    "format_traceparent",
    "get_otlp_exporter",
    "new_span_id",
    "new_trace_id",
    "normalize_trace_id",
    "parse_traceparent",
    "reset_client_ip",
    "reset_span_id",
    "reset_trace_id",
    "reset_user_id",
    "resolve_otlp_traces_url",
    "set_client_ip",
    "set_otlp_exporter",
    "set_span_id",
    "set_trace_id",
    "set_user_id",
    "span_event_json",
    "start_span",
    "user_ip_scope",
]

_trace_id: ContextVar[str] = ContextVar("ai_trace_id", default="")
_span_id: ContextVar[str] = ContextVar("ai_span_id", default="")
_user_id: ContextVar[str] = ContextVar("ai_user_id", default="")
_client_ip: ContextVar[str] = ContextVar("ai_client_ip", default="")

_span_logger = logging.getLogger("ai-query.span")

_HEX = frozenset("0123456789abcdef")


def new_trace_id() -> str:
    """Generate a W3C 32-hex trace identifier."""
    return secrets.token_hex(16)


def new_span_id() -> str:
    """Generate a W3C 16-hex span identifier."""
    return secrets.token_hex(8)


def normalize_trace_id(tid: str) -> str:
    """Normalize a hex string to a 32-character lowercase W3C trace ID."""
    hx = "".join(c for c in (tid or "").lower() if c in _HEX)[:32]
    return hx.rjust(32, "0")


def parse_traceparent(value: str | None) -> tuple[str, str] | None:
    """Parse a W3C ``traceparent`` header into ``(trace_id, parent_span_id)``."""
    if not value:
        return None
    parts = value.strip().split("-")
    if len(parts) != 4:
        return None
    version, tid, sid, flags = (
        parts[0].lower(),
        parts[1].lower(),
        parts[2].lower(),
        parts[3].lower(),
    )
    if len(version) != 2 or not all(c in _HEX for c in version) or version == "ff":
        return None
    if len(flags) != 2 or not all(c in _HEX for c in flags):
        return None
    if len(tid) != 32 or len(sid) != 16:
        return None
    if not all(c in _HEX for c in tid) or not all(c in _HEX for c in sid):
        return None
    if tid == "0" * 32 or sid == "0" * 16:
        return None
    return tid, sid


def format_traceparent(trace_id: str, span_id: str | None = None) -> str:
    """Format a W3C ``traceparent`` header (version 00, sampled flag 01)."""
    sid = span_id or current_span_id() or new_span_id()
    return f"00-{normalize_trace_id(trace_id)}-{sid}-01"


def set_trace_id(trace_id: str) -> Token[str]:
    return _trace_id.set(trace_id or "")


def reset_trace_id(token: Token[str]) -> None:
    _trace_id.reset(token)


def set_span_id(span_id: str) -> Token[str]:
    return _span_id.set(span_id or "")


def reset_span_id(token: Token[str]) -> None:
    _span_id.reset(token)


def current_trace_id() -> str:
    return _trace_id.get()


def current_span_id() -> str:
    return _span_id.get()


def current_traceparent(span_id: str | None = None) -> str:
    tid = current_trace_id()
    if not tid:
        return ""
    return format_traceparent(tid, span_id or current_span_id() or new_span_id())


def set_user_id(user_id: str | None) -> Token[str]:
    return _user_id.set((user_id or "").strip())


def reset_user_id(token: Token[str]) -> None:
    _user_id.reset(token)


def current_user_id() -> str:
    return _user_id.get()


def set_client_ip(client_ip: str | None) -> Token[str]:
    return _client_ip.set((client_ip or "").strip())


def reset_client_ip(token: Token[str]) -> None:
    _client_ip.reset(token)


def current_client_ip() -> str:
    return _client_ip.get()


@contextmanager
def user_ip_scope(user_id: str | None, client_ip: str | None) -> Iterator[None]:
    """Bind trusted user ID and client IP for the duration of the block."""
    ut, ct = set_user_id(user_id), set_client_ip(client_ip)
    try:
        yield
    finally:
        reset_user_id(ut)
        reset_client_ip(ct)


@dataclass
class SpanLink:
    """Link associating a span with an upstream or sibling span."""

    trace_id: str
    span_id: str
    attributes: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_span(cls, span: Span, **attributes: Any) -> SpanLink:
        return cls(trace_id=span.trace_id, span_id=span.span_id, attributes=dict(attributes))

    def as_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"trace_id": self.trace_id, "span_id": self.span_id}
        if self.attributes:
            out["attributes"] = self.attributes
        return out


class Span:
    """Minimal OTel-style span emitting structured JSON span events on finish."""

    def __init__(
        self,
        name: str,
        *,
        kind: str = "internal",
        trace_id: str,
        span_id: str,
        parent_span_id: str | None = None,
        attributes: dict[str, Any] | None = None,
        links: list[SpanLink] | None = None,
    ) -> None:
        self.name = name
        self.kind = kind
        self.trace_id = trace_id
        self.span_id = span_id
        self.parent_span_id = parent_span_id or ""
        self.attributes: dict[str, Any] = dict(attributes or {})
        self.links: list[SpanLink] = list(links or [])
        self.start_monotonic = time.monotonic()
        self.start_monotonic_ns = time.monotonic_ns()
        self.start_unix_ns = time.time_ns()
        self.end_unix_ns = self.start_unix_ns
        self.status = "unset"
        self.error = ""
        self._finished = False
        self.event: dict[str, Any] = {}

    def set_attribute(self, key: str, value: Any) -> None:
        self.attributes[key] = value

    def add_link(self, link: SpanLink) -> None:
        self.links.append(link)

    def as_dict(self) -> dict[str, Any]:
        if self.event:
            return dict(self.event)
        return {
            "event": "span",
            "name": self.name,
            "kind": self.kind,
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "parent_span_id": self.parent_span_id,
            "status": self.status,
        }

    def to_otlp_span(self) -> dict[str, Any]:
        """Serialize this span to the official OTLP/HTTP JSON span schema."""
        return build_otlp_span(
            name=self.name,
            kind=self.kind,
            trace_id=normalize_trace_id(self.trace_id),
            span_id=self.span_id,
            parent_span_id=self.parent_span_id,
            start_unix_ns=self.start_unix_ns,
            end_unix_ns=self.end_unix_ns,
            status=self.status,
            error=self.error,
            attributes=self.attributes,
            links=[lnk.as_dict() for lnk in self.links] if self.links else None,
        )

    def finish(self, status: str = "ok", error: str = "") -> None:
        if self._finished:
            return
        self._finished = True
        self.status = status
        if error:
            self.error = error
        if "error" not in self.attributes and error:
            self.attributes["error"] = error
        elapsed_ns = max(0, time.monotonic_ns() - self.start_monotonic_ns)
        self.end_unix_ns = self.start_unix_ns + elapsed_ns
        duration_ms = round(elapsed_ns / 1_000_000.0, 3)
        event: dict[str, Any] = {
            "event": "span",
            "name": self.name,
            "kind": self.kind,
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "parent_span_id": self.parent_span_id,
            "start_unix_ns": self.start_unix_ns,
            "end_unix_ns": self.end_unix_ns,
            "duration_ms": duration_ms,
            "status": self.status,
        }
        if self.attributes:
            event["attributes"] = self.attributes
        if self.links:
            event["links"] = [lnk.as_dict() for lnk in self.links]
        self.event = event
        exporter = get_otlp_exporter()
        if exporter is not None and exporter.enabled:
            exporter.enqueue(self.to_otlp_span())
            return
        _span_logger.info(
            "span",
            extra={
                "trace_id": self.trace_id,
                "span_id": self.span_id,
                "span_event": event,
            },
        )


@contextmanager
def start_span(
    name: str,
    *,
    kind: str = "internal",
    trace_id: str | None = None,
    parent_span_id: str | None = None,
    attributes: dict[str, Any] | None = None,
    links: list[SpanLink] | None = None,
) -> Iterator[Span]:
    """Start a span bound to contextvars; nested spans inherit the current parent."""
    tid = trace_id or current_trace_id() or new_trace_id()
    parent = parent_span_id if parent_span_id is not None else current_span_id()
    span = Span(
        name,
        kind=kind,
        trace_id=tid,
        span_id=new_span_id(),
        parent_span_id=parent or None,
        attributes=attributes,
        links=links,
    )
    t_trace = set_trace_id(tid)
    t_span = set_span_id(span.span_id)
    try:
        yield span
    except BaseException as exc:
        span.finish("error", str(exc))
        raise
    else:
        if not span._finished:
            span.finish("ok")
    finally:
        reset_span_id(t_span)
        reset_trace_id(t_trace)


def span_event_json(span: Span) -> str:
    """Serialize a span event dictionary to JSON."""
    return json.dumps(span.as_dict(), ensure_ascii=False, default=str)
