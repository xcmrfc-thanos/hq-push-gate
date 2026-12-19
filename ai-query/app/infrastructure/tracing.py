"""轻量 W3C 追踪上下文与 OpenTelemetry 兼容 span 记录（ai-query）。

离线环境未安装 opentelemetry SDK，这里实现与 OTel 相同语义的最小追踪原语：
- trace_id/span_id/父 span 全程通过 contextvars 传播（asyncio 任务自动继承）；
- 入站兼容 X-Trace-Id 与 W3C traceparent，出站（LLM 上游）继续传播两个头；
- 每个 span 结束以结构化 JSON 日志输出（event=span，含 trace_id/span_id/parent_span_id/
  duration_ms/status/attributes/links），可直接被日志/Collector 采集，后续接入 OTel SDK 时
  只需替换导出器，字段语义保持一致；
- 支持 span links（异步/批处理场景关联多个上游 span）。
"""
from __future__ import annotations

import json
import logging
import secrets
import time
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass, field
from typing import Any, Iterator

_trace_id: ContextVar[str] = ContextVar("ai_trace_id", default="")
_span_id: ContextVar[str] = ContextVar("ai_span_id", default="")
_user_id: ContextVar[str] = ContextVar("ai_user_id", default="")
_client_ip: ContextVar[str] = ContextVar("ai_client_ip", default="")

_span_logger = logging.getLogger("ai-query.span")

HEX = set("0123456789abcdef")


def new_trace_id() -> str:
    return secrets.token_hex(8)


def new_span_id() -> str:
    return secrets.token_hex(8)


def normalize_trace_id(tid: str) -> str:
    hx = "".join(c for c in (tid or "").lower() if c in HEX)[:32]
    return hx.rjust(32, "0")


def parse_traceparent(value: str | None) -> tuple[str, str] | None:
    """解析 W3C traceparent，返回 (32位trace_id, 16位parent_span_id)；非法返回 None。"""
    if not value:
        return None
    parts = value.strip().split("-")
    if len(parts) != 4:
        return None
    version, tid, sid = parts[0].lower(), parts[1].lower(), parts[2].lower()
    if len(version) != 2 or not all(c in HEX for c in version) or version == "ff":
        return None
    if len(tid) != 32 or len(sid) != 16:
        return None
    if not all(c in HEX for c in tid) or not all(c in HEX for c in sid):
        return None
    if tid == "0" * 32 or sid == "0" * 16:
        return None
    return tid, sid


def format_traceparent(trace_id: str, span_id: str | None = None) -> str:
    sid = span_id or current_span_id() or new_span_id()
    return f"00-{normalize_trace_id(trace_id)}-{sid}-01"


def _get_header(headers: Any, name: str) -> str:
    if headers is None:
        return ""
    try:
        v = headers.get(name)
        if v:
            return str(v)
    except Exception:  # noqa: BLE001
        pass
    if hasattr(headers, "items"):
        lname = name.lower()
        for k, v in headers.items():
            if str(k).lower() == lname and v:
                return str(v)
    return ""


def trace_id_from_headers(headers: Any) -> str:
    """从请求头提取 trace_id：X-Trace-Id 优先，W3C traceparent 回退。"""
    tid = _get_header(headers, "X-Trace-Id").strip()
    if tid:
        return tid
    parsed = parse_traceparent(_get_header(headers, "traceparent"))
    if parsed:
        return parsed[0]
    return ""


def get_trace_id() -> str:
    return _trace_id.get()


def set_trace_id(trace_id: str):
    return _trace_id.set(trace_id or "")


def reset_trace_id(token) -> None:
    _trace_id.reset(token)


def get_span_id() -> str:
    return _span_id.get()


def set_span_id(span_id: str):
    return _span_id.set(span_id or "")


def reset_span_id(token) -> None:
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


def get_user_id() -> str:
    return _user_id.get()


def set_user_id(user_id: str | None):
    return _user_id.set((user_id or "").strip())


def reset_user_id(token) -> None:
    _user_id.reset(token)


def current_user_id() -> str:
    return _user_id.get()


def set_client_ip(client_ip: str | None):
    return _client_ip.set((client_ip or "").strip())


def reset_client_ip(token) -> None:
    _client_ip.reset(token)


def current_client_ip() -> str:
    return _client_ip.get()


@contextmanager
def user_ip_scope(user_id: str | None, client_ip: str | None) -> Iterator[None]:
    """在作用域内设置可信用户/客户端 IP（测试与中间件复用）。"""
    ut, ct = set_user_id(user_id), set_client_ip(client_ip)
    try:
        yield
    finally:
        reset_user_id(ut)
        reset_client_ip(ct)


@dataclass
class SpanLink:
    trace_id: str
    span_id: str
    attributes: dict[str, Any] = field(default_factory=dict)

    @classmethod
    def from_span(cls, span: "Span", **attributes: Any) -> "SpanLink":
        return cls(trace_id=span.trace_id, span_id=span.span_id, attributes=dict(attributes))

    def as_dict(self) -> dict[str, Any]:
        out: dict[str, Any] = {"trace_id": self.trace_id, "span_id": self.span_id}
        if self.attributes:
            out["attributes"] = self.attributes
        return out


class Span:
    """最小 OTel 风格 span：记录起止时间、属性、状态与 links，并输出 JSON span 日志。"""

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
        self.start_unix_ns = time.time_ns()
        self.status = "unset"
        self.error: str = ""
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

    def finish(self, status: str = "ok", error: str = "") -> None:
        if self._finished:
            return
        self._finished = True
        self.status = status
        if error:
            self.error = error
        if "error" not in self.attributes and error:
            self.attributes["error"] = error
        duration_ms = round((time.monotonic() - self.start_monotonic) * 1000.0, 3)
        event: dict[str, Any] = {
            "event": "span",
            "name": self.name,
            "kind": self.kind,
            "trace_id": self.trace_id,
            "span_id": self.span_id,
            "parent_span_id": self.parent_span_id,
            "start_unix_ns": self.start_unix_ns,
            "duration_ms": duration_ms,
            "status": self.status,
        }
        if self.attributes:
            event["attributes"] = self.attributes
        if self.links:
            event["links"] = [lnk.as_dict() for lnk in self.links]
        self.event = event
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
    """开启一个 span 并绑定上下文（嵌套时自动以当前 span 为 parent）。"""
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
    except BaseException as exc:  # noqa: BLE001 记录异常后原样抛出
        span.finish("error", str(exc))
        raise
    else:
        if not span._finished:
            span.finish("ok")
    finally:
        reset_span_id(t_span)
        reset_trace_id(t_trace)


def span_event_json(span: Span) -> str:
    """事件 JSON（测试/集成分发用）。"""
    return json.dumps(span.as_dict(), ensure_ascii=False, default=str)
