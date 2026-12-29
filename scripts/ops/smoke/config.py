"""Configuration parsing and result reporting models for smoke_e2e."""
from __future__ import annotations

import argparse
import os
import time
from dataclasses import dataclass, field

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
        raise SystemExit(f"invalid port in env {names[0]}={raw!r}: {exc}") from exc
    if not (1 <= port <= 65535):
        raise SystemExit(f"port out of range in env {names[0]}={raw!r}")
    return port


def _compose_url(
    explicit: str,
    env: dict[str, str],
    url_names: tuple[str, ...],
    host_names: tuple[str, ...],
    port_names: tuple[str, ...],
    default_host: str,
    default_port: int,
    scheme: str = "http",
) -> str:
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
    def from_args(cls, args: argparse.Namespace, env: dict[str, str] | None = None) -> Config:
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
            pg_port=int(args.pg_port)
            if args.pg_port
            else _int_env(env, ("HQ_PG_PORT", "PGPORT"), DEFAULT_PG_PORT),
            ch_url=ch_url.rstrip("/"),
            ch_user=_first_env(env, "HQ_CLICKHOUSE_USER", "CH_USER") or "hqpush",
            ch_password=_first_env(env, "HQ_CLICKHOUSE_PASSWORD", "CH_PASSWORD") or "hqpush",
            redis_host=args.redis_host
            or _first_env(env, "HQ_REDIS_HOST", "REDIS_HOST")
            or DEFAULT_HOST,
            redis_port=int(args.redis_port)
            if args.redis_port
            else _int_env(env, ("HQ_REDIS_PORT", "REDIS_PORT"), DEFAULT_REDIS_PORT),
            redis_password=_first_env(env, "HQ_REDIS_PASSWORD", "REDIS_PASSWORD"),
            ai_url=_compose_url(
                args.ai_url,
                env,
                ("HQ_AI_URL", "HQ_AI_QUERY_URL", "AI_QUERY_URL"),
                ("HQ_AI_HOST",),
                ("HQ_AI_PORT",),
                DEFAULT_HOST,
                DEFAULT_AI_PORT,
            ),
            biz_url=_compose_url(
                args.biz_url,
                env,
                ("HQ_BIZ_URL", "HQ_BIZ_SERVICE_URL", "BIZ_SERVICE_URL"),
                ("HQ_BIZ_HOST",),
                ("HQ_BIZ_PORT",),
                DEFAULT_HOST,
                DEFAULT_BIZ_PORT,
            ),
            notify_url=_compose_url(
                args.notify_url,
                env,
                ("HQ_NOTIFY_URL", "NOTIFY_URL"),
                ("HQ_NOTIFY_HOST",),
                ("HQ_NOTIFY_PORT",),
                DEFAULT_HOST,
                DEFAULT_NOTIFY_PORT,
            ),
            internal_token=_first_env(env, "HQ_INTERNAL_TOKEN", "NOTIFY_INTERNAL_TOKEN")
            or DEFAULT_INTERNAL_TOKEN,
            username=_first_env(env, "HQ_SMOKE_USERNAME") or DEFAULT_SMOKE_USER,
            password=_first_env(env, "HQ_SMOKE_PASSWORD") or DEFAULT_SMOKE_PASSWORD,
            webhook_url=args.webhook_url or _first_env(env, "HQ_SMOKE_WEBHOOK_URL"),
            trace_id=f"smoke-{int(time.time() * 1000)}-{os.getpid()}",
        )
