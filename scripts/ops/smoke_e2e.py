#!/usr/bin/env python3
"""全链路端到端冒烟验证脚本（零第三方依赖，仅 Python 标准库 / urllib）。

覆盖范围（按顺序执行，失败不阻断后续独立检查，最终汇总 PASS/SKIP/FAIL）：
  1. 基础设施连通性：PostgreSQL（wire 握手）、ClickHouse（/ping）、Redis（RESP PING）；
  2. 核心服务探针：ai-query / biz-service / notify 的 /healthz 与 /readyz；
  3. ai-query：GET /api/v1/ai/meta、POST /api/v1/ai/screen、POST /api/v1/ai/preview-frequency；
  4. biz-service：登录（必要时自动注册冒烟账号）、规则 Dry-Run、策略雷达创建与清理、模板预览；
  5. notify：X-Trace-Id 透传校验、Webhook Test Ping（需公网 https 地址，受 SSRF 防护约束时给出 SKIP）。

模式说明：
  --mode lite  单机轻量模式（默认）：notify 未启动时记 SKIP；未实现的可选 /readyz 记 SKIP；
  --mode full  完整分布式模式：notify 必须可用，其余核心检查与 lite 相同。

用法：
  python3 scripts/ops/smoke_e2e.py --help
  python3 scripts/ops/smoke_e2e.py --dry-run
  python3 scripts/ops/smoke_e2e.py --mode lite
  python3 scripts/ops/smoke_e2e.py --mode full --webhook-url https://example.com/hook

环境变量（均可用命令行参数覆盖主要 URL）：
  HQ_PG_HOST / HQ_PG_PORT / PGPORT
  HQ_CLICKHOUSE_URL / CH_URL / HQ_CLICKHOUSE_HOST / HQ_CLICKHOUSE_PORT
  HQ_CLICKHOUSE_USER / HQ_CLICKHOUSE_PASSWORD
  HQ_REDIS_HOST / HQ_REDIS_PORT / HQ_REDIS_PASSWORD
  HQ_AI_URL / HQ_AI_PORT（ai-query，默认 http://127.0.0.1:23041）
  HQ_BIZ_URL / HQ_BIZ_PORT（biz-service，默认 http://127.0.0.1:23026）
  HQ_NOTIFY_URL / HQ_NOTIFY_PORT（notify，默认 http://127.0.0.1:23023）
  HQ_INTERNAL_TOKEN / NOTIFY_INTERNAL_TOKEN（内部接口令牌，默认 dev-internal-token）
  HQ_SMOKE_USERNAME / HQ_SMOKE_PASSWORD（冒烟账号，默认 smoke-e2e / Smoke-E2E-2026!）
  HQ_SMOKE_WEBHOOK_URL（notify Webhook Test Ping 目标，必须为公网可达 http/https）
"""
from __future__ import annotations

import argparse
import base64
import json
import os
import socket
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Callable

DEFAULT_HOST = "127.0.0.1"
DEFAULT_PG_PORT = 23001
DEFAULT_REDIS_PORT = 23002
DEFAULT_CH_PORT = 23004
DEFAULT_AI_PORT = 23041
DEFAULT_BIZ_PORT = 23026
DEFAULT_NOTIFY_PORT = 23023
DEFAULT_INTERNAL_TOKEN = "dev-internal-token"
DEFAULT_SMOKE_USER = "smoke-e2e"
DEFAULT_SMOKE_PASSWORD = "Smoke-E2E-2026!"
DEFAULT_TIMEOUT = 5.0


# ---------------------------------------------------------------------------
# 结果模型与输出
# ---------------------------------------------------------------------------


@dataclass
class CheckResult:
    name: str
    status: str  # PASS / SKIP / FAIL
    detail: str = ""
    duration_ms: int = 0


@dataclass
class Report:
    results: list[CheckResult] = field(default_factory=list)

    def add(self, name: str, status: str, detail: str = "", duration_ms: int = 0) -> None:
        self.results.append(CheckResult(name, status, detail, duration_ms))
        suffix = f" - {detail}" if detail else ""
        print(f"[{status}] {name}{suffix}")

    def count(self, status: str) -> int:
        return sum(1 for r in self.results if r.status == status)

    @property
    def failed(self) -> int:
        return self.count("FAIL")

    @property
    def skipped(self) -> int:
        return self.count("SKIP")

    @property
    def passed(self) -> int:
        return self.count("PASS")

    def summary(self) -> str:
        return (
            f"summary: pass={self.passed} skip={self.skipped} "
            f"fail={self.failed} total={len(self.results)}"
        )


class TransportError(RuntimeError):
    """网络层错误（连接拒绝、超时、DNS 失败等）。"""


class CheckFailure(AssertionError):
    """业务断言失败（HTTP 非 2xx、code != 0、响应结构不符等）。"""


# ---------------------------------------------------------------------------
# 配置解析
# ---------------------------------------------------------------------------


def _first_env(env: dict[str, str], *names: str) -> str:
    for name in names:
        val = env.get(name)
        if val is not None and str(val).strip() != "":
            return str(val).strip()
    return ""


def _int_env(env: dict[str, str], names: tuple[str, ...], default: int) -> int:
    raw = _first_env(env, *names)
    if not raw:
        return default
    try:
        port = int(raw)
    except ValueError as exc:
        raise SystemExit(f"invalid port in env {names[0]}={raw!r}: {exc}")
    if not (1 <= port <= 65535):
        raise SystemExit(f"port out of range in env {names[0]}={raw!r}")
    return port


def _compose_url(explicit: str, env: dict[str, str], url_names: tuple[str, ...],
                 host_names: tuple[str, ...], port_names: tuple[str, ...],
                 default_host: str, default_port: int, scheme: str = "http") -> str:
    raw = explicit or _first_env(env, *url_names)
    if raw:
        return raw.rstrip("/")
    host = _first_env(env, *host_names) or default_host
    port = _int_env(env, port_names, default_port)
    return f"{scheme}://{host}:{port}"


@dataclass
class Config:
    mode: str
    dry_run: bool
    timeout: float
    pg_host: str
    pg_port: int
    ch_url: str
    ch_user: str
    ch_password: str
    redis_host: str
    redis_port: int
    redis_password: str
    ai_url: str
    biz_url: str
    notify_url: str
    internal_token: str
    username: str
    password: str
    webhook_url: str
    trace_id: str

    @classmethod
    def from_args(cls, args: argparse.Namespace, env: dict[str, str] | None = None) -> "Config":
        env = dict(os.environ if env is None else env)
        ch_url = args.ch_url or _first_env(env, "HQ_CLICKHOUSE_URL", "CH_URL")
        if not ch_url:
            ch_host = _first_env(env, "HQ_CLICKHOUSE_HOST", "CH_HOST") or DEFAULT_HOST
            ch_port = _int_env(env, ("HQ_CLICKHOUSE_PORT", "CH_PORT"), DEFAULT_CH_PORT)
            ch_url = f"http://{ch_host}:{ch_port}"
        return cls(
            mode=args.mode,
            dry_run=bool(args.dry_run),
            timeout=max(0.5, float(args.timeout)),
            pg_host=args.pg_host or _first_env(env, "HQ_PG_HOST", "PGHOST") or DEFAULT_HOST,
            pg_port=int(args.pg_port) if args.pg_port else _int_env(
                env, ("HQ_PG_PORT", "PGPORT"), DEFAULT_PG_PORT),
            ch_url=ch_url.rstrip("/"),
            ch_user=_first_env(env, "HQ_CLICKHOUSE_USER", "CH_USER") or "hqpush",
            ch_password=_first_env(env, "HQ_CLICKHOUSE_PASSWORD", "CH_PASSWORD") or "hqpush",
            redis_host=args.redis_host or _first_env(
                env, "HQ_REDIS_HOST", "REDIS_HOST") or DEFAULT_HOST,
            redis_port=int(args.redis_port) if args.redis_port else _int_env(
                env, ("HQ_REDIS_PORT", "REDIS_PORT"), DEFAULT_REDIS_PORT),
            redis_password=_first_env(env, "HQ_REDIS_PASSWORD", "REDIS_PASSWORD"),
            ai_url=_compose_url(args.ai_url, env,
                                ("HQ_AI_URL", "HQ_AI_QUERY_URL", "AI_QUERY_URL"),
                                ("HQ_AI_HOST",), ("HQ_AI_PORT",),
                                DEFAULT_HOST, DEFAULT_AI_PORT),
            biz_url=_compose_url(args.biz_url, env,
                                 ("HQ_BIZ_URL", "HQ_BIZ_SERVICE_URL", "BIZ_SERVICE_URL"),
                                 ("HQ_BIZ_HOST",), ("HQ_BIZ_PORT",),
                                 DEFAULT_HOST, DEFAULT_BIZ_PORT),
            notify_url=_compose_url(args.notify_url, env,
                                    ("HQ_NOTIFY_URL", "NOTIFY_URL"),
                                    ("HQ_NOTIFY_HOST",), ("HQ_NOTIFY_PORT",),
                                    DEFAULT_HOST, DEFAULT_NOTIFY_PORT),
            internal_token=_first_env(
                env, "HQ_INTERNAL_TOKEN", "NOTIFY_INTERNAL_TOKEN") or DEFAULT_INTERNAL_TOKEN,
            username=_first_env(env, "HQ_SMOKE_USERNAME") or DEFAULT_SMOKE_USER,
            password=_first_env(env, "HQ_SMOKE_PASSWORD") or DEFAULT_SMOKE_PASSWORD,
            webhook_url=args.webhook_url or _first_env(env, "HQ_SMOKE_WEBHOOK_URL"),
            trace_id=f"smoke-{int(time.time() * 1000)}-{os.getpid()}",
        )


# ---------------------------------------------------------------------------
# 纯 HTTP 客户端（urllib）
# ---------------------------------------------------------------------------


@dataclass
class HttpResponse:
    status: int
    headers: dict[str, str]
    raw: str
    body: Any

    def header(self, name: str) -> str:
        return self.headers.get(name.lower(), "")


def _decode_body(raw: bytes) -> tuple[str, Any]:
    text = raw.decode("utf-8", errors="replace")
    if not text.strip():
        return text, None
    try:
        return text, json.loads(text)
    except ValueError:
        return text, None


def _no_proxy_opener() -> urllib.request.OpenerDirector:
    """本机冒烟直连目标地址，显式绕过 HTTP_PROXY/HTTPS_PROXY 环境变量。"""
    return urllib.request.build_opener(urllib.request.ProxyHandler({}))


def http_request(method: str, url: str, *, payload: Any = None,
                 headers: dict[str, str] | None = None,
                 timeout: float = DEFAULT_TIMEOUT) -> HttpResponse:
    """发送 HTTP 请求并返回统一响应；HTTP 4xx/5xx 不抛异常，网络错误抛 TransportError。"""
    req_headers = {"Accept": "application/json, text/plain, */*"}
    if payload is not None:
        req_headers["Content-Type"] = "application/json"
    if headers:
        req_headers.update(headers)
    data = None
    if payload is not None:
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    req = urllib.request.Request(url, data=data, method=method, headers=req_headers)
    try:
        with _no_proxy_opener().open(req, timeout=timeout) as resp:
            raw = resp.read()
            text, parsed = _decode_body(raw)
            hdrs = {str(k).lower(): str(v) for k, v in resp.headers.items()}
            return HttpResponse(int(resp.status), hdrs, text, parsed)
    except urllib.error.HTTPError as exc:
        raw = exc.read() if exc.fp is not None else b""
        text, parsed = _decode_body(raw)
        hdrs = {str(k).lower(): str(v) for k, v in (exc.headers or {}).items()}
        return HttpResponse(int(exc.code), hdrs, text, parsed)
    except (urllib.error.URLError, socket.timeout, TimeoutError, OSError) as exc:
        reason = getattr(exc, "reason", exc)
        raise TransportError(f"{method} {url} failed: {reason}") from exc


def _snippet(text: str, limit: int = 180) -> str:
    clean = " ".join(str(text or "").split())
    return clean if len(clean) <= limit else clean[:limit] + "..."


def _require_ok_envelope(resp: HttpResponse, label: str) -> dict[str, Any]:
    if not (200 <= resp.status < 300):
        raise CheckFailure(f"{label} HTTP {resp.status}: {_snippet(resp.raw)}")
    if not isinstance(resp.body, dict):
        raise CheckFailure(f"{label} non-JSON response: {_snippet(resp.raw)}")
    if resp.body.get("code") != 0:
        raise CheckFailure(
            f"{label} code={resp.body.get('code')} msg={resp.body.get('msg')!r}")
    return resp.body


def _data_of(resp: HttpResponse, label: str) -> Any:
    env = _require_ok_envelope(resp, label)
    return env.get("data")


# ---------------------------------------------------------------------------
# 基础设施连通性
# ---------------------------------------------------------------------------


def _recv_exact(sock: socket.socket, size: int) -> bytes:
    chunks: list[bytes] = []
    remaining = size
    while remaining > 0:
        chunk = sock.recv(remaining)
        if not chunk:
            break
        chunks.append(chunk)
        remaining -= len(chunk)
    return b"".join(chunks)


def probe_postgres(host: str, port: int, timeout: float) -> str:
    """PostgreSQL 无认证握手探活：发送 SSLRequest，期望服务端返回 S/N 单字节。"""
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(b"\x00\x00\x00\x08\x04\xd2\x16\x2f")  # SSLRequest
        first = _recv_exact(sock, 1)
        if first in (b"S", b"N"):
            return "postgres handshake ok"
        if first == b"E":
            return "postgres reachable (error response to SSLRequest)"
        raise CheckFailure(f"unexpected postgres handshake byte: {first!r}")


def probe_clickhouse(url: str, user: str, password: str, timeout: float) -> str:
    req = urllib.request.Request(url.rstrip("/") + "/ping", method="GET")
    if user or password:
        token = base64.b64encode(f"{user}:{password}".encode("utf-8")).decode("ascii")
        req.add_header("Authorization", f"Basic {token}")
    try:
        with _no_proxy_opener().open(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace").strip()
            if 200 <= int(resp.status) < 300 and raw.lower().startswith("ok"):
                return "clickhouse /ping ok"
            raise CheckFailure(f"clickhouse /ping HTTP {resp.status}: {_snippet(raw)}")
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        raise CheckFailure(f"clickhouse /ping HTTP {exc.code}: {_snippet(raw)}") from exc
    except (urllib.error.URLError, socket.timeout, TimeoutError, OSError) as exc:
        raise TransportError(f"clickhouse /ping failed: {getattr(exc, 'reason', exc)}") from exc


def probe_redis(host: str, port: int, password: str, timeout: float) -> str:
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        stream = sock.makefile("rb")

        def command(parts: list[str]) -> str:
            payload = f"*{len(parts)}\r\n".encode("ascii")
            for part in parts:
                encoded = part.encode("utf-8")
                payload += f"${len(encoded)}\r\n".encode("ascii") + encoded + b"\r\n"
            sock.sendall(payload)
            line = stream.readline().decode("utf-8", errors="replace").strip()
            return line

        if password:
            auth_reply = command(["AUTH", password])
            if not auth_reply.startswith("+OK"):
                raise CheckFailure(f"redis AUTH rejected: {_snippet(auth_reply)}")
        reply = command(["PING"])
        if reply == "+PONG":
            return "redis PONG"
        if reply.startswith("-NOAUTH"):
            raise CheckFailure("redis requires password (set HQ_REDIS_PASSWORD)")
        raise CheckFailure(f"unexpected redis reply: {_snippet(reply)}")


# ---------------------------------------------------------------------------
# 服务健康检查
# ---------------------------------------------------------------------------


def _looks_healthy(resp: HttpResponse) -> bool:
    if resp.status == 404:
        return False
    if not (200 <= resp.status < 300):
        return False
    if isinstance(resp.body, dict):
        if "status" in resp.body and str(resp.body.get("status")).upper() not in ("UP", "OK", "HEALTHY"):
            return False
        if "code" in resp.body and resp.body.get("code") != 0:
            return False
        return True
    text = (resp.raw or "").strip().lower()
    return text in ("", "ok", "ready", "up") or text.startswith("ok")


def check_health_paths(base_url: str, paths: tuple[str, ...], kind: str,
                       timeout: float, *, optional_404: bool) -> tuple[str, str]:
    """依次尝试候选路径；成功返回 PASS，全部 404 且 optional 返回 SKIP。"""
    last = ""
    for path in paths:
        resp = http_request("GET", base_url + path, timeout=timeout)
        if _looks_healthy(resp):
            return "PASS", f"GET {path} -> {resp.status}"
        if resp.status == 404:
            last = f"GET {path} -> 404"
            continue
        raise CheckFailure(
            f"GET {path} -> HTTP {resp.status} {_snippet(resp.raw)}"
        )
    if optional_404:
        return "SKIP", f"{kind} endpoint not implemented ({last})"
    raise CheckFailure(f"{kind} endpoint unavailable ({last})")


# ---------------------------------------------------------------------------
# 业务检查与契约断言
# ---------------------------------------------------------------------------

AI_CONDITION = {"type": "PRICE_ABOVE", "threshold": 1}
DRY_RUN_REQUIRED_FIELDS = (
    "matched", "currentPrice", "currentPct", "currentVolume", "currentAmount", "reason",
)


def assert_ai_meta(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("meta data is not object")
    sort_options = data.get("sort_options")
    query_types = data.get("query_types")
    if not isinstance(sort_options, list) or not sort_options:
        raise CheckFailure("meta missing non-empty sort_options")
    if not isinstance(query_types, list) or not query_types:
        raise CheckFailure("meta missing non-empty query_types")
    return f"sort_options={len(sort_options)} query_types={len(query_types)}"


def assert_ai_screen(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("screen data is not object")
    if "symbols" not in data or not isinstance(data["symbols"], list):
        raise CheckFailure("screen missing symbols[]")
    return f"symbols={len(data['symbols'])}"


def assert_ai_preview_frequency(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("preview-frequency data is not object")
    required = ("days", "avg_daily", "max_daily", "min_daily", "recent")
    missing = [k for k in required if k not in data]
    if missing:
        raise CheckFailure(f"preview-frequency missing fields: {','.join(missing)}")
    if not isinstance(data.get("recent"), list):
        raise CheckFailure("preview-frequency recent is not list")
    for item in data["recent"]:
        if not isinstance(item, dict) or "date" not in item or "hits" not in item:
            raise CheckFailure("preview-frequency recent item must contain date/hits")
    return (
        f"days={data.get('days')} avg_daily={data.get('avg_daily')} "
        f"recent={len(data['recent'])}"
    )


def assert_dry_run(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("dry-run data is not object")
    missing = [k for k in DRY_RUN_REQUIRED_FIELDS if k not in data]
    if missing:
        raise CheckFailure(f"dry-run missing fields: {','.join(missing)}")
    if not isinstance(data.get("matched"), bool):
        raise CheckFailure("dry-run matched must be boolean")
    return f"matched={data['matched']} reason={str(data.get('reason', ''))[:60]}"


def assert_template_preview(data: Any) -> str:
    if not isinstance(data, dict):
        raise CheckFailure("preview-template data is not object")
    if not isinstance(data.get("rendered"), str):
        raise CheckFailure("preview-template missing rendered string")
    if not isinstance(data.get("sample"), dict):
        raise CheckFailure("preview-template missing sample object")
    return f"rendered={_snippet(data['rendered'], 60)}"


def build_dry_run_payload() -> dict[str, Any]:
    return {
        "market": "A_SHARE",
        "symbol": "600519",
        "ruleType": "PRICE_ABOVE",
        "condition": {"threshold": 1},
    }


def build_radar_payload(name: str) -> dict[str, Any]:
    return {
        "name": name,
        "market": "A_SHARE",
        "condition": AI_CONDITION,
        "filters": {},
        "sortBy": "pct_desc",
        "intervalSec": 60,
        "channelPrefer": "webhook",
        "cooldownSec": 300,
        "tradingHoursOnly": False,
        "endpointIds": [],
    }


def build_template_payload() -> dict[str, Any]:
    return {
        "endpointType": "webhook",
        "templateBody": "{{symbol}}|{{name}}|{{price}}|{{pct}}|{{hit_reason}}",
    }


def build_preview_frequency_payload() -> dict[str, Any]:
    return {
        "condition": AI_CONDITION,
        "filters": {},
        "market": "A_SHARE",
        "days": 7,
    }


# ---------------------------------------------------------------------------
# 冒烟执行
# ---------------------------------------------------------------------------


@dataclass
class RuntimeState:
    ai_reachable: bool = False
    biz_reachable: bool = False
    notify_reachable: bool = False
    biz_token: str = ""
    user_id: str = ""
    radar_id: str = ""


def _run_step(report: Report, name: str, fn: Callable[[], tuple[str, str] | str]) -> str:
    """执行单步检查并统一捕获异常为 FAIL，返回状态。"""
    start = time.monotonic()
    try:
        outcome = fn()
        if isinstance(outcome, tuple):
            status, detail = outcome
        else:
            status, detail = "PASS", str(outcome or "")
    except CheckFailure as exc:
        status, detail = "FAIL", str(exc)
    except TransportError as exc:
        status, detail = "FAIL", str(exc)
    except Exception as exc:  # noqa: BLE001 冒烟脚本需完整收集所有失败项
        status, detail = "FAIL", f"{type(exc).__name__}: {exc}"
    elapsed = int((time.monotonic() - start) * 1000)
    report.add(name, status, detail, elapsed)
    return status


def _plan_steps(cfg: Config) -> list[tuple[str, str]]:
    """dry-run 展示的计划清单（与 live 检查名称保持一致）。"""
    steps: list[tuple[str, str]] = [
        ("infra.postgres", f"tcp {cfg.pg_host}:{cfg.pg_port} (SSLRequest handshake)"),
        ("infra.clickhouse", f"GET {cfg.ch_url}/ping"),
        ("infra.redis", f"tcp {cfg.redis_host}:{cfg.redis_port} (RESP PING)"),
        ("service.ai-query.healthz", f"GET {cfg.ai_url}/healthz"),
        ("service.ai-query.readyz", f"GET {cfg.ai_url}/readyz"),
        ("service.biz-service.healthz",
         f"GET {cfg.biz_url}/healthz -> fallback /actuator/health/liveness"),
        ("service.biz-service.readyz",
         f"GET {cfg.biz_url}/readyz -> fallback /actuator/health/readiness"),
        ("service.notify.healthz", f"GET {cfg.notify_url}/healthz"),
        ("service.notify.readyz", f"GET {cfg.notify_url}/readyz"),
        ("ai.meta", f"GET {cfg.ai_url}/api/v1/ai/meta"),
        ("ai.screen", f"POST {cfg.ai_url}/api/v1/ai/screen"),
        ("ai.preview_frequency",
         f"POST {cfg.ai_url}/api/v1/ai/preview-frequency (condition=PRICE_ABOVE)"),
        ("biz.login", f"POST {cfg.biz_url}/api/v1/auth/login (user={cfg.username})"),
        ("biz.rules_dry_run", f"POST {cfg.biz_url}/api/v1/rules/dry-run"),
        ("biz.radar_create", f"POST {cfg.biz_url}/api/v1/radars"),
        ("biz.radar_cleanup", f"DELETE {cfg.biz_url}/api/v1/radars/{{id}}"),
        ("biz.template_preview",
         f"POST {cfg.biz_url}/api/v1/hooks/endpoints/preview-template"),
        ("notify.trace_propagation", f"GET {cfg.notify_url}/healthz (X-Trace-Id 透传校验)"),
        ("notify.webhook_test_ping",
         (f"POST {cfg.notify_url}/internal/v1/hooks/endpoint-test -> {cfg.webhook_url}"
          if cfg.webhook_url else
          "POST /internal/v1/hooks/endpoint-test (需 --webhook-url/HQ_SMOKE_WEBHOOK_URL，否则 SKIP)")),
    ]
    return steps


def run_dry_run(cfg: Config) -> int:
    report = Report()
    print(f"[smoke_e2e] mode={cfg.mode} dry_run=true (no network I/O)")
    for name, plan in _plan_steps(cfg):
        report.add(name, "SKIP", f"dry-run: would run {plan}")
    print(report.summary())
    print("dry-run result: OK (planned only, no requests sent)")
    return 0


def run_live(cfg: Config) -> int:
    report = Report()
    state = RuntimeState()
    print(f"[smoke_e2e] mode={cfg.mode} dry_run=false timeout={cfg.timeout}s")

    # 1) 基础设施连通性
    _run_step(report, "infra.postgres",
              lambda: probe_postgres(cfg.pg_host, cfg.pg_port, cfg.timeout))
    _run_step(report, "infra.clickhouse",
              lambda: probe_clickhouse(cfg.ch_url, cfg.ch_user, cfg.ch_password, cfg.timeout))
    _run_step(report, "infra.redis",
              lambda: probe_redis(cfg.redis_host, cfg.redis_port,
                                  cfg.redis_password, cfg.timeout))

    # 2) 核心服务 /healthz 与 /readyz
    def _service_health(which: str) -> None:
        optional_service = (which == "notify" and cfg.mode == "lite")
        if which == "ai":
            base, health_paths, ready_paths = (
                cfg.ai_url, ("/healthz",), ("/readyz",))
        elif which == "biz":
            base, health_paths, ready_paths = (
                cfg.biz_url,
                ("/healthz", "/actuator/health/liveness"),
                ("/readyz", "/actuator/health/readiness"),
            )
        else:
            base, health_paths, ready_paths = (
                cfg.notify_url, ("/healthz",), ("/readyz",))
        reachable = False

        def _h() -> tuple[str, str]:
            nonlocal reachable
            try:
                outcome = check_health_paths(
                    base, health_paths, "healthz", cfg.timeout, optional_404=False)
            except TransportError as exc:
                if optional_service:
                    return "SKIP", f"service not deployed in lite mode ({exc})"
                raise
            if outcome[0] == "PASS":
                reachable = True
            return outcome

        _run_step(report, f"service.{which}.healthz", _h)
        if not reachable:
            if optional_service:
                report.add(f"service.{which}.readyz", "SKIP", "service not reachable in lite mode")
            else:
                report.add(f"service.{which}.readyz", "SKIP", "skipped after healthz failure")
            return

        def _r() -> tuple[str, str]:
            try:
                return check_health_paths(
                    base, ready_paths, "readyz", cfg.timeout, optional_404=True)
            except TransportError as exc:
                if optional_service:
                    return "SKIP", f"service not deployed in lite mode ({exc})"
                raise

        _run_step(report, f"service.{which}.readyz", _r)

    _service_health("ai")
    state.ai_reachable = any(
        r.name == "service.ai.healthz" and r.status == "PASS" for r in report.results)
    _service_health("biz")
    state.biz_reachable = any(
        r.name == "service.biz-service.healthz" and r.status == "PASS" for r in report.results)
    _service_health("notify")
    state.notify_reachable = any(
        r.name == "service.notify.healthz" and r.status == "PASS" for r in report.results)

    # 3) ai-query API
    if state.ai_reachable:
        def _ai_meta() -> str:
            resp = http_request("GET", cfg.ai_url + "/api/v1/ai/meta",
                                headers={"X-Trace-Id": cfg.trace_id}, timeout=cfg.timeout)
            return assert_ai_meta(_data_of(resp, "AI meta"))

        _run_step(report, "ai.meta", _ai_meta)

        def _ai_screen() -> str:
            resp = http_request("POST", cfg.ai_url + "/api/v1/ai/screen",
                                payload={"condition": AI_CONDITION, "limit": 5,
                                         "market": "A_SHARE", "sort_by": "pct_desc"},
                                headers={"X-Trace-Id": cfg.trace_id}, timeout=cfg.timeout)
            return assert_ai_screen(_data_of(resp, "AI screen"))

        _run_step(report, "ai.screen", _ai_screen)

        def _ai_preview() -> str:
            resp = http_request("POST", cfg.ai_url + "/api/v1/ai/preview-frequency",
                                payload=build_preview_frequency_payload(),
                                headers={"X-Trace-Id": cfg.trace_id}, timeout=cfg.timeout)
            return assert_ai_preview_frequency(_data_of(resp, "AI preview-frequency"))

        _run_step(report, "ai.preview_frequency", _ai_preview)
    else:
        for name in ("ai.meta", "ai.screen", "ai.preview_frequency"):
            report.add(name, "SKIP", "skipped: ai-query unreachable")

    # 4) biz-service 业务链路
    if state.biz_reachable:
        def _login() -> str:
            def _post_login() -> HttpResponse:
                return http_request(
                    "POST", cfg.biz_url + "/api/v1/auth/login",
                    payload={"username": cfg.username, "password": cfg.password},
                    headers={"X-Trace-Id": cfg.trace_id}, timeout=cfg.timeout)

            resp = _post_login()
            if resp.status in (400, 401, 404):
                # 首次冒烟自动注册，然后再次走正式登录接口
                reg = http_request(
                    "POST", cfg.biz_url + "/api/v1/auth/register",
                    payload={"username": cfg.username, "password": cfg.password},
                    headers={"X-Trace-Id": cfg.trace_id}, timeout=cfg.timeout)
                if not (200 <= reg.status < 300 and isinstance(reg.body, dict)
                        and reg.body.get("code") == 0):
                    # 已存在时回到登录接口校验凭据，避免掩盖真正错误
                    reg = _post_login()
                else:
                    resp = _post_login()
            data = _data_of(resp, "biz login")
            if not isinstance(data, dict) or not data.get("access_token"):
                raise CheckFailure("biz login response missing data.access_token")
            state.biz_token = str(data["access_token"])
            state.user_id = str(data.get("user_id") or "")
            return f"user_id={state.user_id} token_len={len(state.biz_token)}"

        login_status = _run_step(report, "biz.login", _login)

        def _auth_headers() -> dict[str, str]:
            return {"Authorization": f"Bearer {state.biz_token}",
                    "X-Trace-Id": cfg.trace_id}

        if login_status == "PASS":
            def _dry_run() -> str:
                resp = http_request(
                    "POST", cfg.biz_url + "/api/v1/rules/dry-run",
                    payload=build_dry_run_payload(), headers=_auth_headers(),
                    timeout=cfg.timeout)
                return assert_dry_run(_data_of(resp, "biz rules dry-run"))

            _run_step(report, "biz.rules_dry_run", _dry_run)

            def _radar_create() -> str:
                name = f"smoke-e2e-{int(time.time())}"
                resp = http_request(
                    "POST", cfg.biz_url + "/api/v1/radars",
                    payload=build_radar_payload(name), headers=_auth_headers(),
                    timeout=cfg.timeout)
                data = _data_of(resp, "biz radar create")
                if not isinstance(data, dict) or not data.get("id"):
                    raise CheckFailure("radar create response missing data.id")
                state.radar_id = str(data["id"])
                return f"id={state.radar_id} name={name}"

            create_status = _run_step(report, "biz.radar_create", _radar_create)

            if create_status == "PASS" and state.radar_id:
                def _radar_cleanup() -> str:
                    resp = http_request(
                        "DELETE",
                        cfg.biz_url + "/api/v1/radars/" + urllib.parse.quote(state.radar_id),
                        headers=_auth_headers(), timeout=cfg.timeout)
                    _data_of(resp, "biz radar cleanup")
                    return f"deleted id={state.radar_id}"

                _run_step(report, "biz.radar_cleanup", _radar_cleanup)
            else:
                report.add("biz.radar_cleanup", "SKIP", "skipped: radar not created")

            def _template_preview() -> str:
                resp = http_request(
                    "POST", cfg.biz_url + "/api/v1/hooks/endpoints/preview-template",
                    payload=build_template_payload(), headers=_auth_headers(),
                    timeout=cfg.timeout)
                return assert_template_preview(_data_of(resp, "template preview"))

            _run_step(report, "biz.template_preview", _template_preview)
        else:
            for name in ("biz.rules_dry_run", "biz.radar_create",
                         "biz.radar_cleanup", "biz.template_preview"):
                report.add(name, "SKIP", "skipped: biz login failed")
    else:
        for name in ("biz.login", "biz.rules_dry_run", "biz.radar_create",
                     "biz.radar_cleanup", "biz.template_preview"):
            report.add(name, "SKIP", "skipped: biz-service unreachable")

    # 5) notify Trace 透传 + Webhook Test Ping
    if state.notify_reachable:
        def _notify_trace() -> str:
            trace = f"{cfg.trace_id}-notify"
            resp = http_request("GET", cfg.notify_url + "/healthz",
                                headers={"X-Trace-Id": trace}, timeout=cfg.timeout)
            if not (200 <= resp.status < 300):
                raise CheckFailure(f"notify /healthz HTTP {resp.status}")
            echoed = resp.header("X-Trace-Id")
            if echoed != trace:
                raise CheckFailure(
                    f"notify X-Trace-Id mismatch: sent={trace!r} got={echoed!r}")
            return f"X-Trace-Id echoed ({trace})"

        _run_step(report, "notify.trace_propagation", _notify_trace)

        def _notify_ping() -> tuple[str, str]:
            if not cfg.webhook_url:
                return (
                    "SKIP",
                    "no public https webhook target configured "
                    "(set --webhook-url or HQ_SMOKE_WEBHOOK_URL); "
                    "X-Trace-Id propagation verified above",
                )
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
                "POST", cfg.notify_url + "/internal/v1/hooks/endpoint-test",
                payload=body,
                headers={"X-Internal-Token": cfg.internal_token, "X-Trace-Id": trace},
                timeout=cfg.timeout)
            data = _data_of(resp, "notify webhook test ping")
            echoed = resp.header("X-Trace-Id")
            if echoed != trace:
                raise CheckFailure(
                    f"notify X-Trace-Id mismatch on ping: sent={trace!r} got={echoed!r}")
            if not isinstance(data, dict) or data.get("delivered") is not True:
                raise CheckFailure(f"webhook ping not delivered: {data!r}")
            status_code = data.get("status_code")
            if not isinstance(status_code, int) or not (200 <= status_code < 300):
                raise CheckFailure(f"webhook ping upstream status_code={status_code}")
            return (
                "PASS",
                f"delivered=true status_code={status_code} latency_ms={data.get('latency_ms')} "
                f"X-Trace-Id echoed",
            )

        _run_step(report, "notify.webhook_test_ping", _notify_ping)
    else:
        if cfg.mode == "full":
            report.add("notify.trace_propagation", "FAIL", "notify service unreachable")
            report.add("notify.webhook_test_ping", "FAIL", "notify service unreachable")
        else:
            report.add("notify.trace_propagation", "SKIP", "notify not deployed in lite mode")
            report.add("notify.webhook_test_ping", "SKIP", "notify not deployed in lite mode")

    print(report.summary())
    if report.failed:
        print(f"smoke result: FAILED ({report.failed} failure(s))")
        return 1
    print("smoke result: OK")
    return 0


# ---------------------------------------------------------------------------
# 内建自测（纯函数，无网络），用于验证脚本自身契约断言与配置解析
# ---------------------------------------------------------------------------


def self_test() -> int:
    failures: list[str] = []

    def check(cond: bool, label: str) -> None:
        if not cond:
            failures.append(label)

    env = {
        "HQ_PG_PORT": "24001",
        "HQ_REDIS_PORT": "24002",
        "HQ_CLICKHOUSE_PORT": "24004",
        "HQ_AI_PORT": "24041",
        "HQ_BIZ_PORT": "24026",
        "HQ_NOTIFY_PORT": "24023",
        "HQ_INTERNAL_TOKEN": "tok",
        "HQ_SMOKE_USERNAME": "tester",
        "HQ_SMOKE_PASSWORD": "secret1",
        "HQ_SMOKE_WEBHOOK_URL": "https://example.com/hook",
    }
    args = argparse.Namespace(
        mode="lite", dry_run=True, timeout=5.0,
        pg_host=None, pg_port=None, ch_url=None,
        redis_host=None, redis_port=None,
        ai_url=None, biz_url=None, notify_url=None,
        webhook_url=None,
    )
    cfg = Config.from_args(args, env)
    check(cfg.pg_port == 24001, "env pg port override")
    check(cfg.redis_port == 24002, "env redis port override")
    check(cfg.ch_url == "http://127.0.0.1:24004", "env clickhouse port override")
    check(cfg.ai_url == "http://127.0.0.1:24041", "env ai port override")
    check(cfg.biz_url == "http://127.0.0.1:24026", "env biz port override")
    check(cfg.notify_url == "http://127.0.0.1:24023", "env notify port override")
    check(cfg.internal_token == "tok", "internal token env")
    check(cfg.username == "tester" and cfg.password == "secret1", "smoke creds env")
    check(cfg.webhook_url == "https://example.com/hook", "webhook url env")

    check(assert_ai_meta({"sort_options": [1], "query_types": [1]}) != "", "meta validator")
    check(assert_ai_screen({"symbols": []}) != "", "screen validator")
    check(assert_ai_preview_frequency({
        "days": 7, "avg_daily": 0.0, "max_daily": 0, "min_daily": 0,
        "recent": [{"date": "2026-01-01", "hits": 0}],
    }) != "", "preview-frequency validator")
    check(assert_dry_run({
        "matched": False, "currentPrice": None, "currentPct": None,
        "currentVolume": None, "currentAmount": None, "reason": "no snapshot",
    }) != "", "dry-run validator")
    check(assert_template_preview({
        "rendered": "600519", "sample": {"symbol": "600519"},
    }) != "", "template validator")
    check(set(DRY_RUN_REQUIRED_FIELDS) == {
        "matched", "currentPrice", "currentPct", "currentVolume",
        "currentAmount", "reason",
    }, "dry-run frozen fields")
    check(build_preview_frequency_payload()["condition"] == AI_CONDITION,
          "preview frequency payload")
    check(build_radar_payload("n")["condition"] == AI_CONDITION, "radar payload")
    check(build_template_payload()["endpointType"] == "webhook", "template payload")

    for bad in (
        lambda: assert_ai_meta({"sort_options": [], "query_types": [1]}),
        lambda: assert_ai_screen({"items": []}),
        lambda: assert_ai_preview_frequency({"days": 7}),
        lambda: assert_dry_run({"matched": "yes"}),
        lambda: assert_template_preview({"rendered": "", "sample": []}),
    ):
        try:
            bad()
        except CheckFailure:
            pass
        else:
            failures.append("negative validator did not raise")

    # dry-run 计划不含任何网络调用且步骤名稳定
    plan_names = [name for name, _ in _plan_steps(cfg)]
    expected = {
        "infra.postgres", "infra.clickhouse", "infra.redis",
        "service.ai-query.healthz", "service.ai-query.readyz",
        "service.biz-service.healthz", "service.biz-service.readyz",
        "service.notify.healthz", "service.notify.readyz",
        "ai.meta", "ai.screen", "ai.preview_frequency",
        "biz.login", "biz.rules_dry_run", "biz.radar_create",
        "biz.radar_cleanup", "biz.template_preview",
        "notify.trace_propagation", "notify.webhook_test_ping",
    }
    check(set(plan_names) == expected, "dry-run plan covers all frozen checks")
    check(len(plan_names) == len(set(plan_names)), "dry-run plan names unique")

    if failures:
        print("self-test FAILED:")
        for item in failures:
            print(f"  - {item}")
        return 1
    print(f"self-test OK ({len(plan_names)} planned checks verified)")
    return 0


# ---------------------------------------------------------------------------
# CLI
# ---------------------------------------------------------------------------


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog="smoke_e2e.py",
        description=(
            "一键全链路端到端冒烟验证（仅 Python 标准库/urllib，无第三方依赖）："
            "基础设施连通性、服务 /healthz & /readyz、AIQuery、规则/雷达/模板预览、"
            "notify X-Trace-Id 透传与 Webhook Test Ping。"
        ),
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog=(
            "示例:\n"
            "  python3 scripts/ops/smoke_e2e.py --dry-run\n"
            "  python3 scripts/ops/smoke_e2e.py --mode lite\n"
            "  python3 scripts/ops/smoke_e2e.py --mode full --webhook-url https://example.com/hook\n"
            "\n"
            "环境变量覆盖端口: HQ_PG_PORT / HQ_REDIS_PORT / HQ_CLICKHOUSE_PORT / "
            "HQ_AI_PORT / HQ_BIZ_PORT / HQ_NOTIFY_PORT\n"
            "环境变量覆盖地址: HQ_AI_URL / HQ_BIZ_URL / HQ_NOTIFY_URL / HQ_CLICKHOUSE_URL\n"
            "其他: HQ_INTERNAL_TOKEN / HQ_SMOKE_USERNAME / HQ_SMOKE_PASSWORD / "
            "HQ_SMOKE_WEBHOOK_URL\n"
            "退出码: 0 全部通过或跳过；1 存在失败项；2 参数错误。"
        ),
    )
    parser.add_argument("--mode", choices=("lite", "full"), default="lite",
                        help="lite=轻量模式（默认，notify 可缺省跳过）；full=完整模式（notify 必须可用）")
    parser.add_argument("--dry-run", action="store_true",
                        help="仅打印检查计划与目标地址，不发起任何网络请求，退出码 0")
    parser.add_argument("--timeout", type=float, default=DEFAULT_TIMEOUT,
                        help=f"单次网络请求超时秒数（默认 {DEFAULT_TIMEOUT}）")
    parser.add_argument("--ai-url", default="",
                        help="覆盖 ai-query 基址（默认取 HQ_AI_URL 或 http://127.0.0.1:23041）")
    parser.add_argument("--biz-url", default="",
                        help="覆盖 biz-service 基址（默认取 HQ_BIZ_URL 或 http://127.0.0.1:23026）")
    parser.add_argument("--notify-url", default="",
                        help="覆盖 notify 基址（默认取 HQ_NOTIFY_URL 或 http://127.0.0.1:23023）")
    parser.add_argument("--ch-url", default="",
                        help="覆盖 ClickHouse HTTP 基址（默认取 HQ_CLICKHOUSE_URL 或 http://127.0.0.1:23004）")
    parser.add_argument("--pg-host", default="", help="覆盖 PostgreSQL 主机")
    parser.add_argument("--pg-port", type=int, default=0, help="覆盖 PostgreSQL 端口")
    parser.add_argument("--redis-host", default="", help="覆盖 Redis 主机")
    parser.add_argument("--redis-port", type=int, default=0, help="覆盖 Redis 端口")
    parser.add_argument("--webhook-url", default="",
                        help="notify Webhook Test Ping 的目标公网 https 地址（受 SSRF 防护约束）")
    parser.add_argument("--self-test", action="store_true",
                        help="运行脚本内建纯函数自测（不访问网络）")
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    if args.self_test:
        return self_test()
    cfg = Config.from_args(args)
    if cfg.dry_run:
        return run_dry_run(cfg)
    return run_live(cfg)


if __name__ == "__main__":
    raise SystemExit(main())
