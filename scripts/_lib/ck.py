"""Shared ClickHouse HTTP client helpers with header-based Basic Auth and host guards."""
from __future__ import annotations

import base64
import ipaddress
import json
import os
import socket
import urllib.parse
import urllib.request
from typing import Any

LOCAL_HOSTS = frozenset({"localhost", "127.0.0.1", "::1"})


class ClickHouseSecurityError(ValueError):
    """Raised when a ClickHouse target URL violates host policy."""


def basic_auth_header(user: str | None = None, password: str | None = None) -> dict[str, str]:
    """Return HTTP Basic Auth header (never passes credentials in query strings)."""
    u = user if user is not None else os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
    p = password if password is not None else os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
    if not u and not p:
        return {}
    token = base64.b64encode(f"{u}:{p}".encode()).decode("ascii")
    return {"Authorization": f"Basic {token}"}


def _cluster_allowed(allow_cluster: bool | None) -> bool:
    if allow_cluster is not None:
        return allow_cluster
    return os.environ.get("HQ_CK_ALLOW_CLUSTER", "").strip().lower() in ("1", "true", "yes")


def _cluster_allowlist() -> set[str]:
    raw = os.environ.get("HQ_CK_ALLOWED_HOSTS", "")
    return {h.strip().lower() for h in raw.split(",") if h.strip()}


def validate_ck_url(base_url: str, *, allow_cluster: bool | None = None) -> str:
    """Validate ClickHouse HTTP(S) URL against loopback or explicit cluster allowlist."""
    parsed = urllib.parse.urlparse((base_url or "").strip())
    if parsed.scheme not in ("http", "https") or not parsed.hostname:
        raise ClickHouseSecurityError(f"invalid ClickHouse URL: {base_url!r}")
    host = parsed.hostname.lower()
    if host in LOCAL_HOSTS:
        infos = socket.getaddrinfo(host, None)
        for info in infos:
            ip = ipaddress.ip_address(info[4][0])
            if not ip.is_loopback:
                raise ClickHouseSecurityError(f"loopback host {host} resolved to {ip}")
        return base_url.rstrip("/")

    if _cluster_allowed(allow_cluster):
        allowlist = _cluster_allowlist()
        if not allowlist or host in allowlist:
            return base_url.rstrip("/")
        raise ClickHouseSecurityError(f"ClickHouse host not in HQ_CK_ALLOWED_HOSTS: {host}")

    raise ClickHouseSecurityError(f"non-loopback ClickHouse host blocked: {base_url}")


def _multipart_form(fields: dict[str, str]) -> tuple[bytes, str]:
    boundary = "----hqpushgateckboundary"
    chunks: list[bytes] = []
    for k, v in fields.items():
        chunks.append(f"--{boundary}\r\n".encode("ascii"))
        chunks.append(f'Content-Disposition: form-data; name="{k}"\r\n\r\n'.encode())
        chunks.append(v.encode("utf-8"))
        chunks.append(b"\r\n")
    chunks.append(f"--{boundary}--\r\n".encode("ascii"))
    return b"".join(chunks), f"multipart/form-data; boundary={boundary}"


def ck_post_text(
    base_url: str,
    sql: str,
    params: dict[str, str] | None = None,
    *,
    user: str | None = None,
    password: str | None = None,
    timeout: int = 30,
    allow_cluster: bool | None = None,
) -> str:
    """Execute a parameterized ClickHouse query via POST multipart/form-data and return raw text."""
    target = validate_ck_url(base_url, allow_cluster=allow_cluster)
    fields: dict[str, str] = {"query": sql}
    if params:
        for k, v in params.items():
            fields[f"param_{k}"] = v
    body, content_type = _multipart_form(fields)
    headers = {**basic_auth_header(user, password), "Content-Type": content_type}
    req = urllib.request.Request(f"{target}/", data=body, headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        return resp.read().decode("utf-8")


def ck_post_query(
    base_url: str,
    sql: str,
    params: dict[str, str] | None = None,
    *,
    user: str | None = None,
    password: str | None = None,
    timeout: int = 30,
    allow_cluster: bool | None = None,
) -> dict[str, Any]:
    """Execute a parameterized ClickHouse query via POST multipart/form-data."""
    raw = ck_post_text(
        base_url,
        sql,
        params,
        user=user,
        password=password,
        timeout=timeout,
        allow_cluster=allow_cluster,
    )
    return json.loads(raw) if raw.strip() else {}


def ck_insert_body(
    base_url: str,
    query: str,
    body: bytes | str,
    *,
    params: dict[str, str] | None = None,
    user: str | None = None,
    password: str | None = None,
    timeout: int = 60,
    allow_cluster: bool | None = None,
) -> None:
    """Execute a ClickHouse POST write with query params in URL and payload in body."""
    target = validate_ck_url(base_url, allow_cluster=allow_cluster)
    qs: dict[str, str] = {"query": query}
    if params:
        for k, v in params.items():
            qs[f"param_{k}"] = v
    data = body.encode("utf-8") if isinstance(body, str) else body
    headers = {**basic_auth_header(user, password), "Content-Type": "text/plain; charset=utf-8"}
    req = urllib.request.Request(
        f"{target}/?{urllib.parse.urlencode(qs)}",
        data=data,
        headers=headers,
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        resp.read()
