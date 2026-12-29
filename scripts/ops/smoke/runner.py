"""Execution engine for dry-run and live end-to-end smoke checks."""
from __future__ import annotations

import time
import urllib.parse
from collections.abc import Callable
from dataclasses import dataclass

from .assertions import (
    AI_CONDITION,
    assert_ai_meta,
    assert_ai_preview_frequency,
    assert_ai_screen,
    assert_dry_run,
    assert_template_preview,
    build_dry_run_payload,
    build_preview_frequency_payload,
    build_radar_payload,
    build_template_payload,
)
from .config import Config, Report
from .transport import (
    CheckFailure,
    HttpResponse,
    TransportError,
    check_health_paths,
    data_of,
    http_request,
    probe_clickhouse,
    probe_postgres,
    probe_redis,
)


@dataclass
class RuntimeState:
    ai_reachable: bool = False
    biz_reachable: bool = False
    notify_reachable: bool = False
    biz_token: str = ""
    user_id: str = ""
    radar_id: str = ""


def _run_step(report: Report, name: str, fn: Callable[[], tuple[str, str] | str]) -> str:
    start = time.monotonic()
    try:
        outcome = fn()
        status, detail = outcome if isinstance(outcome, tuple) else ("PASS", str(outcome or ""))
    except (CheckFailure, TransportError) as exc:
        status, detail = "FAIL", str(exc)
    except Exception as exc:  # noqa: BLE001 collect every failure in one run
        status, detail = "FAIL", f"{type(exc).__name__}: {exc}"
    report.add(name, status, detail, int((time.monotonic() - start) * 1000))
    return status


def plan_steps(cfg: Config) -> list[tuple[str, str]]:
    """Return ordered planned step names and descriptions matching live execution."""
    return [
        ("infra.postgres", f"tcp {cfg.pg_host}:{cfg.pg_port} (SSLRequest handshake)"),
        ("infra.clickhouse", f"GET {cfg.ch_url}/ping"),
        ("infra.redis", f"tcp {cfg.redis_host}:{cfg.redis_port} (RESP PING)"),
        ("service.ai-query.healthz", f"GET {cfg.ai_url}/healthz"),
        ("service.ai-query.readyz", f"GET {cfg.ai_url}/readyz"),
        ("service.biz-service.healthz", f"GET {cfg.biz_url}/healthz -> /actuator/health/liveness"),
        ("service.biz-service.readyz", f"GET {cfg.biz_url}/readyz -> /actuator/health/readiness"),
        ("service.notify.healthz", f"GET {cfg.notify_url}/healthz"),
        ("service.notify.readyz", f"GET {cfg.notify_url}/readyz"),
        ("ai.meta", f"GET {cfg.ai_url}/api/v1/ai/meta"),
        ("ai.screen", f"POST {cfg.ai_url}/api/v1/ai/screen"),
        ("ai.preview_frequency", f"POST {cfg.ai_url}/api/v1/ai/preview-frequency"),
        ("biz.login", f"POST {cfg.biz_url}/api/v1/auth/login (user={cfg.username})"),
        ("biz.rules_dry_run", f"POST {cfg.biz_url}/api/v1/rules/dry-run"),
        ("biz.radar_create", f"POST {cfg.biz_url}/api/v1/radars"),
        ("biz.radar_cleanup", f"DELETE {cfg.biz_url}/api/v1/radars/{{id}}"),
        ("biz.template_preview", f"POST {cfg.biz_url}/api/v1/hooks/endpoints/preview-template"),
        ("notify.trace_propagation", f"GET {cfg.notify_url}/healthz (traceparent)"),
        (
            "notify.webhook_test_ping",
            f"POST {cfg.notify_url}/internal/v1/hooks/endpoint-test -> {cfg.webhook_url}"
            if cfg.webhook_url
            else "POST /internal/v1/hooks/endpoint-test (requires --webhook-url, else SKIP)",
        ),
    ]


def run_dry_run(cfg: Config) -> int:
    report = Report()
    print(f"[smoke_e2e] mode={cfg.mode} dry_run=true (no network I/O)")
    for name, plan in plan_steps(cfg):
        report.add(name, "SKIP", f"dry-run: would run {plan}")
    print(report.summary())
    print("dry-run result: OK (planned only, no requests sent)")
    return 0


def _check_service_health(
    report: Report,
    label: str,
    base: str,
    health_paths: tuple[str, ...],
    ready_paths: tuple[str, ...],
    timeout: float,
    *,
    optional_service: bool,
) -> bool:
    reachable = False

    def _h() -> tuple[str, str]:
        nonlocal reachable
        try:
            outcome = check_health_paths(base, health_paths, "healthz", timeout, optional_404=False)
        except TransportError as exc:
            if optional_service:
                return "SKIP", f"service not deployed in lite mode ({exc})"
            raise
        if outcome[0] == "PASS":
            reachable = True
        return outcome

    _run_step(report, f"service.{label}.healthz", _h)
    if not reachable:
        reason = "service not reachable in lite mode" if optional_service else "skipped after healthz failure"
        report.add(f"service.{label}.readyz", "SKIP", reason)
        return False

    def _r() -> tuple[str, str]:
        try:
            return check_health_paths(base, ready_paths, "readyz", timeout, optional_404=True)
        except TransportError as exc:
            if optional_service:
                return "SKIP", f"service not deployed in lite mode ({exc})"
            raise

    _run_step(report, f"service.{label}.readyz", _r)
    return True


def _run_ai_checks(report: Report, cfg: Config, state: RuntimeState) -> None:
    if not state.ai_reachable:
        for name in ("ai.meta", "ai.screen", "ai.preview_frequency"):
            report.add(name, "SKIP", "skipped: ai-query unreachable")
        return
    headers = {"traceparent": f"00-{cfg.trace_id[:32].encode().hex()[:32]}-0000000000000001-01"}
    _run_step(
        report,
        "ai.meta",
        lambda: assert_ai_meta(
            data_of(
                http_request("GET", f"{cfg.ai_url}/api/v1/ai/meta", headers=headers, timeout=cfg.timeout),
                "AI meta",
            )
        ),
    )
    _run_step(
        report,
        "ai.screen",
        lambda: assert_ai_screen(
            data_of(
                http_request(
                    "POST",
                    f"{cfg.ai_url}/api/v1/ai/screen",
                    payload={"condition": AI_CONDITION, "limit": 5, "market": "A_SHARE", "sort_by": "pct_desc"},
                    headers=headers,
                    timeout=cfg.timeout,
                ),
                "AI screen",
            )
        ),
    )
    _run_step(
        report,
        "ai.preview_frequency",
        lambda: assert_ai_preview_frequency(
            data_of(
                http_request(
                    "POST",
                    f"{cfg.ai_url}/api/v1/ai/preview-frequency",
                    payload=build_preview_frequency_payload(),
                    headers=headers,
                    timeout=cfg.timeout,
                ),
                "AI preview-frequency",
            )
        ),
    )


def _run_biz_checks(report: Report, cfg: Config, state: RuntimeState) -> None:
    if not state.biz_reachable:
        for name in (
            "biz.login",
            "biz.rules_dry_run",
            "biz.radar_create",
            "biz.radar_cleanup",
            "biz.template_preview",
        ):
            report.add(name, "SKIP", "skipped: biz-service unreachable")
        return

    def _post_login() -> HttpResponse:
        return http_request(
            "POST",
            f"{cfg.biz_url}/api/v1/auth/login",
            payload={"username": cfg.username, "password": cfg.password},
            headers={"X-Trace-Id": cfg.trace_id},
            timeout=cfg.timeout,
        )

    def _login() -> str:
        resp = _post_login()
        if resp.status in (400, 401, 404):
            reg = http_request(
                "POST",
                f"{cfg.biz_url}/api/v1/auth/register",
                payload={"username": cfg.username, "password": cfg.password},
                headers={"X-Trace-Id": cfg.trace_id},
                timeout=cfg.timeout,
            )
            if 200 <= reg.status < 300 and isinstance(reg.body, dict) and reg.body.get("code") == 0:
                resp = _post_login()
        data = data_of(resp, "biz login")
        if not isinstance(data, dict) or not data.get("access_token"):
            raise CheckFailure("biz login response missing data.access_token")
        state.biz_token = str(data["access_token"])
        state.user_id = str(data.get("user_id") or "")
        return f"user_id={state.user_id} token_len={len(state.biz_token)}"

    if _run_step(report, "biz.login", _login) != "PASS":
        for name in ("biz.rules_dry_run", "biz.radar_create", "biz.radar_cleanup", "biz.template_preview"):
            report.add(name, "SKIP", "skipped: biz login failed")
        return

    auth = {"Authorization": f"Bearer {state.biz_token}", "X-Trace-Id": cfg.trace_id}
    _run_step(
        report,
        "biz.rules_dry_run",
        lambda: assert_dry_run(
            data_of(
                http_request(
                    "POST",
                    f"{cfg.biz_url}/api/v1/rules/dry-run",
                    payload=build_dry_run_payload(),
                    headers=auth,
                    timeout=cfg.timeout,
                ),
                "biz rules dry-run",
            )
        ),
    )

    def _radar_create() -> str:
        name = f"smoke-e2e-{int(time.time())}"
        data = data_of(
            http_request(
                "POST",
                f"{cfg.biz_url}/api/v1/radars",
                payload=build_radar_payload(name),
                headers=auth,
                timeout=cfg.timeout,
            ),
            "biz radar create",
        )
        if not isinstance(data, dict) or not data.get("id"):
            raise CheckFailure("radar create response missing data.id")
        state.radar_id = str(data["id"])
        return f"id={state.radar_id} name={name}"

    if _run_step(report, "biz.radar_create", _radar_create) == "PASS" and state.radar_id:
        _run_step(
            report,
            "biz.radar_cleanup",
            lambda: (
                data_of(
                    http_request(
                        "DELETE",
                        f"{cfg.biz_url}/api/v1/radars/{urllib.parse.quote(state.radar_id)}",
                        headers=auth,
                        timeout=cfg.timeout,
                    ),
                    "biz radar cleanup",
                )
                or f"deleted id={state.radar_id}"
            ),
        )
    else:
        report.add("biz.radar_cleanup", "SKIP", "skipped: radar not created")

    _run_step(
        report,
        "biz.template_preview",
        lambda: assert_template_preview(
            data_of(
                http_request(
                    "POST",
                    f"{cfg.biz_url}/api/v1/hooks/endpoints/preview-template",
                    payload=build_template_payload(),
                    headers=auth,
                    timeout=cfg.timeout,
                ),
                "template preview",
            )
        ),
    )


def _run_notify_checks(report: Report, cfg: Config, state: RuntimeState) -> None:
    if not state.notify_reachable:
        status = "FAIL" if cfg.mode == "full" else "SKIP"
        reason = "notify service unreachable" if cfg.mode == "full" else "notify not deployed in lite mode"
        report.add("notify.trace_propagation", status, reason)
        report.add("notify.webhook_test_ping", status, reason)
        return

    def _notify_trace() -> str:
        trace = f"{cfg.trace_id}-notify"
        resp = http_request("GET", f"{cfg.notify_url}/healthz", headers={"X-Trace-Id": trace}, timeout=cfg.timeout)
        if not (200 <= resp.status < 300):
            raise CheckFailure(f"notify /healthz HTTP {resp.status}")
        echoed = resp.header("X-Trace-Id")
        if echoed != trace:
            raise CheckFailure(f"notify X-Trace-Id mismatch: sent={trace!r} got={echoed!r}")
        return f"X-Trace-Id echoed ({trace})"

    _run_step(report, "notify.trace_propagation", _notify_trace)

    def _notify_ping() -> tuple[str, str]:
        if not cfg.webhook_url:
            return "SKIP", "no webhook target configured (set --webhook-url or HQ_SMOKE_WEBHOOK_URL)"
        trace = f"{cfg.trace_id}-ping"
        body = {
            "user_id": state.user_id or "smoke-e2e",
            "name": "smoke-e2e-ping",
            "endpoint_type": "webhook",
            "target_url": cfg.webhook_url,
            "target_secret": "smoke-test-secret",
            "template_body": '{"event":"hook_ping","symbol":"{{symbol}}","price":"{{price}}"}',
        }
        resp = http_request(
            "POST",
            f"{cfg.notify_url}/internal/v1/hooks/endpoint-test",
            payload=body,
            headers={"X-Internal-Token": cfg.internal_token, "X-Trace-Id": trace},
            timeout=cfg.timeout,
        )
        data = data_of(resp, "notify webhook test ping")
        echoed = resp.header("X-Trace-Id")
        if echoed != trace:
            raise CheckFailure(f"notify X-Trace-Id mismatch on ping: sent={trace!r} got={echoed!r}")
        if not isinstance(data, dict) or data.get("delivered") is not True:
            raise CheckFailure(f"webhook ping not delivered: {data!r}")
        status_code = data.get("status_code")
        if not isinstance(status_code, int) or not (200 <= status_code < 300):
            raise CheckFailure(f"webhook ping upstream status_code={status_code}")
        return "PASS", f"delivered=true status_code={status_code} latency_ms={data.get('latency_ms')}"

    _run_step(report, "notify.webhook_test_ping", _notify_ping)


def run_live(cfg: Config) -> int:
    report = Report()
    state = RuntimeState()
    print(f"[smoke_e2e] mode={cfg.mode} dry_run=false timeout={cfg.timeout}s")

    _run_step(report, "infra.postgres", lambda: probe_postgres(cfg.pg_host, cfg.pg_port, cfg.timeout))
    _run_step(
        report,
        "infra.clickhouse",
        lambda: probe_clickhouse(cfg.ch_url, cfg.ch_user, cfg.ch_password, cfg.timeout),
    )
    _run_step(
        report,
        "infra.redis",
        lambda: probe_redis(cfg.redis_host, cfg.redis_port, cfg.redis_password, cfg.timeout),
    )

    state.ai_reachable = _check_service_health(
        report, "ai-query", cfg.ai_url, ("/healthz",), ("/readyz",), cfg.timeout, optional_service=False
    )
    state.biz_reachable = _check_service_health(
        report,
        "biz-service",
        cfg.biz_url,
        ("/healthz", "/actuator/health/liveness"),
        ("/readyz", "/actuator/health/readiness"),
        cfg.timeout,
        optional_service=False,
    )
    state.notify_reachable = _check_service_health(
        report,
        "notify",
        cfg.notify_url,
        ("/healthz",),
        ("/readyz",),
        cfg.timeout,
        optional_service=(cfg.mode == "lite"),
    )

    _run_ai_checks(report, cfg, state)
    _run_biz_checks(report, cfg, state)
    _run_notify_checks(report, cfg, state)

    print(report.summary())
    if report.failed:
        print(f"smoke result: FAILED ({report.failed} failure(s))")
        return 1
    print("smoke result: OK")
    return 0
