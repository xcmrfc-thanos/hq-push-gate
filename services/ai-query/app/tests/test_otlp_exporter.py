"""Unit tests for the zero-dependency OTLP/HTTP JSON span exporter."""
from __future__ import annotations

import json
import logging

import httpx

from app.infrastructure.otlp_exporter import (
    OTLPHttpExporter,
    resolve_otlp_traces_url,
    set_otlp_exporter,
)
from app.infrastructure.tracing import SpanLink, start_span
from app.tests.conftest import run


def test_resolve_otlp_traces_url():
    assert resolve_otlp_traces_url("") == ""
    assert resolve_otlp_traces_url("   ") == ""
    assert resolve_otlp_traces_url("http://otel:4318") == "http://otel:4318/v1/traces"
    assert resolve_otlp_traces_url("http://otel:4318/") == "http://otel:4318/v1/traces"
    assert resolve_otlp_traces_url("http://otel:4318/v1/traces") == "http://otel:4318/v1/traces"


def test_otlp_exporter_from_env_defaults_and_disabled(monkeypatch, caplog):
    monkeypatch.delenv("OTEL_EXPORTER_OTLP_ENDPOINT", raising=False)
    monkeypatch.delenv("OTEL_SERVICE_NAME", raising=False)
    disabled = OTLPHttpExporter.from_env()
    assert not disabled.enabled
    assert disabled.service_name == "ai-query"
    assert disabled.enqueue({"name": "ignored"}) is False

    prev = set_otlp_exporter(disabled)
    try:
        with caplog.at_level(logging.INFO, logger="ai-query.span"):
            with start_span("fallback.stdout", trace_id="abcdef1234567890"):
                pass
    finally:
        set_otlp_exporter(prev)
    assert any(r.name == "ai-query.span" and hasattr(r, "span_event") for r in caplog.records)

    monkeypatch.setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://collector.local:4318/")
    monkeypatch.setenv("OTEL_SERVICE_NAME", "custom-ai-query")
    enabled = OTLPHttpExporter.from_env()
    assert enabled.enabled
    assert enabled.traces_url == "http://collector.local:4318/v1/traces"
    assert enabled.service_name == "custom-ai-query"


def test_otlp_exporter_schema_parent_child_nanos_and_links():
    requests: list[tuple[str, str, dict]] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        requests.append((request.method, str(request.url), json.loads(request.content.decode("utf-8"))))
        return httpx.Response(200, json={"partialSuccess": {}})

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        exporter = OTLPHttpExporter(
            "http://collector.test:4318",
            service_name="ai-query-svc",
            batch_size=10,
            http_client=client,
        )
        prev = set_otlp_exporter(exporter)
        try:
            with start_span(
                "http.ai_query",
                kind="server",
                trace_id="abcdef0123456789abcdef0123456789",
                attributes={
                    "http.method": "POST",
                    "http.status_code": 200,
                    "ok": True,
                    "ratio": 0.75,
                    "tags": ["a", "b"],
                },
            ) as parent:
                with start_span(
                    "ck.screen",
                    kind="client",
                    links=[SpanLink.from_span(parent, relation="cause")],
                ):
                    pass
        finally:
            set_otlp_exporter(prev)

        flushed = await exporter.flush_once()
        await exporter.shutdown()
        await client.aclose()

        assert flushed == 2
        assert exporter.exported_count == 2
        assert exporter.dropped_count == 0
        assert len(requests) == 1
        method, url, body = requests[0]
        assert method == "POST"
        assert url == "http://collector.test:4318/v1/traces"

        rs_list = body["resourceSpans"]
        assert len(rs_list) == 1
        res_attrs = {a["key"]: a["value"] for a in rs_list[0]["resource"]["attributes"]}
        assert res_attrs["service.name"] == {"stringValue": "ai-query-svc"}

        scope_spans = rs_list[0]["scopeSpans"]
        assert len(scope_spans) == 1
        spans = {s["name"]: s for s in scope_spans[0]["spans"]}
        assert set(spans) == {"http.ai_query", "ck.screen"}

        root = spans["http.ai_query"]
        sub = spans["ck.screen"]
        assert root["traceId"] == "abcdef0123456789abcdef0123456789"
        assert len(root["spanId"]) == 16
        assert "parentSpanId" not in root
        assert root["kind"] == 2  # SERVER
        assert root["status"] == {"code": 1}  # OK

        assert sub["traceId"] == root["traceId"]
        assert sub["parentSpanId"] == root["spanId"]
        assert sub["kind"] == 3  # CLIENT
        assert sub["links"][0]["traceId"] == root["traceId"]
        assert sub["links"][0]["spanId"] == root["spanId"]
        assert sub["links"][0]["attributes"] == [
            {"key": "relation", "value": {"stringValue": "cause"}}
        ]

        for span_obj in (root, sub):
            start_ns = int(span_obj["startTimeUnixNano"])
            end_ns = int(span_obj["endTimeUnixNano"])
            assert start_ns > 1_000_000_000_000_000_000
            assert end_ns >= start_ns

        attrs = {a["key"]: a["value"] for a in root["attributes"]}
        assert attrs["http.method"] == {"stringValue": "POST"}
        assert attrs["http.status_code"] == {"intValue": "200"}
        assert attrs["ok"] == {"boolValue": True}
        assert attrs["ratio"] == {"doubleValue": 0.75}
        assert attrs["tags"] == {"arrayValue": {"values": [{"stringValue": "a"}, {"stringValue": "b"}]}}

    run(case())


def test_otlp_exporter_drop_oldest_on_queue_overflow():
    sent_names: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content.decode("utf-8"))
        for span in body["resourceSpans"][0]["scopeSpans"][0]["spans"]:
            sent_names.append(span["name"])
        return httpx.Response(200)

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        exporter = OTLPHttpExporter(
            "http://collector.test:4318",
            max_queue_size=2,
            batch_size=2,
            http_client=client,
        )
        assert exporter.enqueue({"name": "s1"}) is True
        assert exporter.enqueue({"name": "s2"}) is True
        assert exporter.enqueue({"name": "s3"}) is False
        assert exporter.dropped_count == 1
        assert exporter.queue_size == 2
        await exporter.flush_once()
        await exporter.shutdown()
        await client.aclose()
        assert sent_names == ["s2", "s3"]

    run(case())


def test_otlp_exporter_fail_open_on_collector_500_and_timeout():
    calls = 0

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal calls
        calls += 1
        if calls == 1:
            return httpx.Response(500, text="collector overloaded")
        raise httpx.ReadTimeout("collector timed out")

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        exporter = OTLPHttpExporter(
            "http://collector.test:4318",
            batch_size=1,
            http_client=client,
        )
        exporter.enqueue({"name": "s1"})
        exporter.enqueue({"name": "s2"})

        assert await exporter.flush_once() == 0
        assert await exporter.flush_once() == 0
        assert exporter.failed_batches == 2
        assert exporter.dropped_count == 2
        assert exporter.exported_count == 0
        assert exporter.queue_size == 0

        await exporter.shutdown()
        await client.aclose()

    run(case())


def test_otlp_exporter_background_flush_and_shutdown_drain():
    received: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        body = json.loads(request.content.decode("utf-8"))
        for span in body["resourceSpans"][0]["scopeSpans"][0]["spans"]:
            received.append(span["name"])
        return httpx.Response(200)

    async def case() -> None:
        client = httpx.AsyncClient(transport=httpx.MockTransport(handler))
        exporter = OTLPHttpExporter(
            "http://collector.test:4318",
            batch_size=4,
            flush_interval=60.0,
            http_client=client,
        )
        exporter.start()
        for i in range(5):
            exporter.enqueue({"name": f"span-{i}"})
        await exporter.shutdown(timeout=2.0)
        await client.aclose()
        assert received == [f"span-{i}" for i in range(5)]
        assert exporter.exported_count == 5

    run(case())
