"""Standard-library HTTP, TCP, and infrastructure probes for smoke_e2e."""
from __future__ import annotations

import base64
import json
import socket
import urllib.error
import urllib.request
from dataclasses import dataclass
from typing import Any

from .config import DEFAULT_TIMEOUT


class TransportError(RuntimeError):
    """Network-level error (refused connection, timeout, DNS failure)."""


class CheckFailure(AssertionError):
    """Contract assertion failure (bad HTTP status, code != 0, malformed payload)."""


@dataclass
class HttpResponse:
    status: int
    headers: dict[str, str]
    raw: str
    body: Any

    def header(self, name: str) -> str:
        return self.headers.get(name.lower(), "")


def snippet(text: str, limit: int = 180) -> str:
    clean = " ".join(str(text or "").split())
    return clean if len(clean) <= limit else clean[:limit] + "..."


def _decode_body(raw: bytes) -> tuple[str, Any]:
    text = raw.decode("utf-8", errors="replace")
    if not text.strip():
        return text, None
    try:
        return text, json.loads(text)
    except ValueError:
        return text, None


def _no_proxy_opener() -> urllib.request.OpenerDirector:
    return urllib.request.build_opener(urllib.request.ProxyHandler({}))


def http_request(
    method: str,
    url: str,
    *,
    payload: Any = None,
    headers: dict[str, str] | None = None,
    timeout: float = DEFAULT_TIMEOUT,
) -> HttpResponse:
    """Send an HTTP request without proxies; HTTP 4xx/5xx are returned as responses."""
    req_headers = {"Accept": "application/json, text/plain, */*"}
    if payload is not None:
        req_headers["Content-Type"] = "application/json"
    if headers:
        req_headers.update(headers)
    data = json.dumps(payload, ensure_ascii=False).encode("utf-8") if payload is not None else None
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
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        raise TransportError(f"{method} {url} failed: {getattr(exc, 'reason', exc)}") from exc


def require_ok_envelope(resp: HttpResponse, label: str) -> dict[str, Any]:
    if not (200 <= resp.status < 300):
        raise CheckFailure(f"{label} HTTP {resp.status}: {snippet(resp.raw)}")
    if not isinstance(resp.body, dict):
        raise CheckFailure(f"{label} non-JSON response: {snippet(resp.raw)}")
    if resp.body.get("code") != 0:
        raise CheckFailure(f"{label} code={resp.body.get('code')} msg={resp.body.get('msg')!r}")
    return resp.body


def data_of(resp: HttpResponse, label: str) -> Any:
    return require_ok_envelope(resp, label).get("data")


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
    """Verify PostgreSQL TCP reachability using an SSLRequest wire handshake."""
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        sock.sendall(b"\x00\x00\x00\x08\x04\xd2\x16\x2f")
        first = _recv_exact(sock, 1)
        if first in (b"S", b"N"):
            return "postgres handshake ok"
        if first == b"E":
            return "postgres reachable (error response to SSLRequest)"
        raise CheckFailure(f"unexpected postgres handshake byte: {first!r}")


def probe_clickhouse(url: str, user: str, password: str, timeout: float) -> str:
    """Verify ClickHouse HTTP ``/ping`` with header-based Basic Auth."""
    req = urllib.request.Request(url.rstrip("/") + "/ping", method="GET")
    if user or password:
        token = base64.b64encode(f"{user}:{password}".encode()).decode("ascii")
        req.add_header("Authorization", f"Basic {token}")
    try:
        with _no_proxy_opener().open(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace").strip()
            if 200 <= int(resp.status) < 300 and raw.lower().startswith("ok"):
                return "clickhouse /ping ok"
            raise CheckFailure(f"clickhouse /ping HTTP {resp.status}: {snippet(raw)}")
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode("utf-8", errors="replace")
        raise CheckFailure(f"clickhouse /ping HTTP {exc.code}: {snippet(raw)}") from exc
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        raise TransportError(f"clickhouse /ping failed: {getattr(exc, 'reason', exc)}") from exc


def probe_redis(host: str, port: int, password: str, timeout: float) -> str:
    """Verify Redis TCP reachability using RESP ``PING``."""
    with socket.create_connection((host, port), timeout=timeout) as sock:
        sock.settimeout(timeout)
        stream = sock.makefile("rb")

        def command(parts: list[str]) -> str:
            payload = f"*{len(parts)}\r\n".encode("ascii")
            for part in parts:
                encoded = part.encode("utf-8")
                payload += f"${len(encoded)}\r\n".encode("ascii") + encoded + b"\r\n"
            sock.sendall(payload)
            return stream.readline().decode("utf-8", errors="replace").strip()

        if password:
            auth_reply = command(["AUTH", password])
            if not auth_reply.startswith("+OK"):
                raise CheckFailure(f"redis AUTH rejected: {snippet(auth_reply)}")
        reply = command(["PING"])
        if reply == "+PONG":
            return "redis PONG"
        if reply.startswith("-NOAUTH"):
            raise CheckFailure("redis requires password (set HQ_REDIS_PASSWORD)")
        raise CheckFailure(f"unexpected redis reply: {snippet(reply)}")


def _looks_healthy(resp: HttpResponse) -> bool:
    if resp.status == 404 or not (200 <= resp.status < 300):
        return False
    if isinstance(resp.body, dict):
        if "status" in resp.body and str(resp.body.get("status")).upper() not in ("UP", "OK", "HEALTHY"):
            return False
        if "code" in resp.body and resp.body.get("code") != 0:
            return False
        return True
    text = (resp.raw or "").strip().lower()
    return text in ("", "ok", "ready", "up") or text.startswith("ok")


def check_health_paths(
    base_url: str,
    paths: tuple[str, ...],
    kind: str,
    timeout: float,
    *,
    optional_404: bool,
) -> tuple[str, str]:
    """Probe candidate health paths in order; return SKIP when optional and all 404."""
    last = ""
    for path in paths:
        resp = http_request("GET", base_url + path, timeout=timeout)
        if _looks_healthy(resp):
            return "PASS", f"GET {path} -> {resp.status}"
        if resp.status == 404:
            last = f"GET {path} -> 404"
            continue
        raise CheckFailure(f"GET {path} -> HTTP {resp.status} {snippet(resp.raw)}")
    if optional_404:
        return "SKIP", f"{kind} endpoint not implemented ({last})"
    raise CheckFailure(f"{kind} endpoint unavailable ({last})")
