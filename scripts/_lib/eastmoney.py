"""Shared SSRF-guarded Eastmoney HTTP helpers for backfill and reconciliation scripts."""
from __future__ import annotations

import ipaddress
import json
import socket
import urllib.parse
import urllib.request
from typing import Any

USER_AGENT = "hq-push-gate-backfill/1.0"


class SecurityError(ValueError):
    """Raised when an outbound request fails scheme, host, or IP policy checks."""


def _assert_public_host(hostname: str) -> None:
    infos = socket.getaddrinfo(hostname, None)
    for info in infos:
        ip = ipaddress.ip_address(info[4][0])
        if ip.is_private or ip.is_loopback or ip.is_link_local or ip.is_reserved:
            raise SecurityError(f"{hostname} resolves to non-public {ip}")


def eastmoney_secid(symbol: str) -> str:
    """Convert a 6-digit A-share code into Eastmoney ``secid`` format."""
    if len(symbol) == 6 and symbol[0] in "0134689":
        return ("1." if symbol[0] == "6" else "0.") + symbol
    raise ValueError(f"unsupported symbol {symbol!r}")


def external_get_json(url: str, allowed_hosts: set[str], timeout: int = 10) -> dict[str, Any]:
    """Fetch JSON over HTTPS from an allowlisted public hostname with redirects disabled."""
    parsed = urllib.parse.urlparse(url)
    hostname = parsed.hostname
    if parsed.scheme != "https" or hostname is None or hostname not in allowed_hosts:
        raise SecurityError(f"blocked url: scheme={parsed.scheme} host={hostname}")
    _assert_public_host(hostname)

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, *args: Any, **kwargs: Any) -> Any:
            return None

    opener = urllib.request.build_opener(NoRedirect)
    req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    with opener.open(req, timeout=timeout) as resp:
        return json.loads(resp.read().decode("utf-8"))  # type: ignore[no-any-return]


def external_get_json_multi(urls: list[str], allowed_hosts: set[str], timeout: int = 10) -> dict[str, Any]:
    """Try mirror URLs in order and raise only if every mirror fails."""
    last_err: Exception = SecurityError("no urls provided")
    for url in urls:
        try:
            return external_get_json(url, allowed_hosts, timeout)
        except Exception as exc:  # noqa: BLE001 rotate to next mirror
            last_err = exc
    raise last_err
