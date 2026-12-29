"""Structured JSON logging for ai-query with automatic trace and span context."""
from __future__ import annotations

import json
import logging
import os
import sys
from datetime import UTC, datetime
from typing import Any

from .tracing import current_span_id, current_trace_id

_RESERVED = {
    "name", "msg", "args", "levelname", "levelno", "pathname", "filename", "module",
    "exc_info", "exc_text", "stack_info", "lineno", "funcName", "created", "msecs",
    "relativeCreated", "thread", "threadName", "processName", "process", "message",
    "taskName", "trace_id", "span_id", "service",
}


class JsonFormatter(logging.Formatter):
    def __init__(self, service: str = "ai-query") -> None:
        super().__init__()
        self.service = service

    def format(self, record: logging.LogRecord) -> str:
        payload: dict[str, Any] = {
            "ts": datetime.now(UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            "level": record.levelname,
            "service": self.service,
            "logger": record.name,
            "msg": record.getMessage(),
        }
        trace_id = getattr(record, "trace_id", "") or current_trace_id()
        if trace_id:
            payload["trace_id"] = trace_id
        span_id = getattr(record, "span_id", "") or current_span_id()
        if span_id:
            payload["span_id"] = span_id
        for key, value in record.__dict__.items():
            if key in _RESERVED or key.startswith("_"):
                continue
            if key == "span_event" and isinstance(value, dict):
                payload["span"] = value
                continue
            payload[key] = value
        if record.exc_info:
            payload["exc"] = self.formatException(record.exc_info)
        return json.dumps(payload, ensure_ascii=False, default=str)


def configure_logging(level: int | str | None = None, service: str = "ai-query", force: bool = False) -> None:
    """配置根 logger 为 JSON 输出（测试运行时不抢占 pytest 日志捕获）。"""
    if not force and ("PYTEST_CURRENT_TEST" in os.environ or "pytest" in sys.modules):
        return
    if os.environ.get("AI_QUERY_LOG_JSON", "1").strip().lower() in ("0", "false", "off"):
        return
    root = logging.getLogger()
    for h in root.handlers:
        if getattr(h, "_ai_json", False):
            return
    if isinstance(level, str):
        log_level = logging.getLevelName(level.upper())
        if not isinstance(log_level, int):
            log_level = logging.INFO
    elif isinstance(level, int):
        log_level = level
    else:
        log_level = logging.INFO
    root.setLevel(log_level)
    handler = logging.StreamHandler(sys.stdout)
    handler.setFormatter(JsonFormatter(service))
    handler._ai_json = True
    root.handlers[:] = [handler]
