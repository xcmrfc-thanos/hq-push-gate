"""Trusted proxy resolution, client IP extraction, and JWT identity verification."""
from __future__ import annotations

import base64
import binascii
import hashlib
import hmac
import ipaddress
import json
import os
import re
import time
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

DEFAULT_TRUSTED_PROXIES = "127.0.0.1,::1"
_UID_RE = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_JTI_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
_IPNet = ipaddress.IPv4Network | ipaddress.IPv6Network


@dataclass(frozen=True)
class TrustedProxyConfig:
    """Allowlist of direct peer IP networks and hostnames permitted to supply forwarding headers."""

    networks: tuple[_IPNet, ...] = ()
    names: frozenset[str] = frozenset()

    @classmethod
    def from_env(cls, raw: str | None = None) -> TrustedProxyConfig:
        if raw is None:
            raw = os.environ.get("HQ_TRUSTED_PROXIES", DEFAULT_TRUSTED_PROXIES)
        nets: list[_IPNet] = []
        names: set[str] = set()
        for item in (raw or "").split(","):
            item = item.strip()
            if not item:
                continue
            if "/" in item:
                try:
                    nets.append(ipaddress.ip_network(item, strict=False))
                    continue
                except ValueError:
                    pass
            try:
                ip = ipaddress.ip_address(item.strip("[]"))
                nets.append(
                    ipaddress.ip_network(
                        f"{ip}/{'32' if ip.version == 4 else '128'}",
                        strict=False,
                    )
                )
            except ValueError:
                names.add(item.lower())
        return cls(tuple(nets), frozenset(names))

    def is_trusted(self, host: str | None) -> bool:
        if not host:
            return False
        h = host.strip()
        if h.startswith("[") and h.endswith("]"):
            h = h[1:-1]
        try:
            ip = ipaddress.ip_address(h.split("%", 1)[0])
        except ValueError:
            return h.lower() in self.names
        return any(ip in net for net in self.networks)


def _normalize_ip(raw: str | None) -> str | None:
    if not raw:
        return None
    v = raw.strip()
    if v.startswith("[") and v.endswith("]"):
        v = v[1:-1]
    try:
        return str(ipaddress.ip_address(v.split("%", 1)[0]))
    except ValueError:
        return None


def resolve_client_ip(peer_host: str | None, xff: str | None, cfg: TrustedProxyConfig) -> str | None:
    """Extract client IP by stripping trusted proxies from the right of ``X-Forwarded-For``."""
    peer = (peer_host or "").strip()
    if not peer:
        return None
    if not cfg.is_trusted(peer):
        return _normalize_ip(peer) or peer
    if not xff or not xff.strip():
        return _normalize_ip(peer) or peer
    chain = [p.strip() for p in xff.split(",") if p.strip()]
    candidate = _normalize_ip(peer) or peer
    for raw in reversed(chain):
        ip = _normalize_ip(raw)
        if ip is None:
            return candidate
        candidate = ip
        if not cfg.is_trusted(ip):
            return ip
    return candidate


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


def _valid_uid(uid: Any) -> str | None:
    if not uid:
        return None
    s = str(uid).strip()
    return s if _UID_RE.match(s) else None


def _valid_jti(jti: Any) -> str | None:
    if not jti:
        return None
    s = str(jti).strip()
    return s if _JTI_RE.match(s) else None


def _b64url_decode(seg: str) -> bytes:
    return base64.urlsafe_b64decode(seg + "=" * (-len(seg) % 4))


_JWT_KEYRING_CACHE: tuple[tuple[str, str], dict[str, bytes]] | None = None


def _parse_jwt_keyring_raw(raw_keys: str, raw_single: str) -> dict[str, bytes]:
    keys: dict[str, bytes] = {}
    if raw_keys:
        for entry in raw_keys.split(","):
            entry = entry.strip()
            if not entry:
                continue
            kid, sep, secret = entry.partition("=")
            if sep and kid.strip() and secret.strip():
                keys[kid.strip()] = secret.strip().encode("utf-8")
    if raw_single and "default" not in keys:
        keys["default"] = raw_single.encode("utf-8")
    return keys


def parse_jwt_keyring(env: Mapping[str, str] | None = None) -> dict[str, bytes]:
    """Parse ``HQ_JWT_KEYS`` (``kid=secret,...``) and optional ``HQ_JWT_SECRET`` fallback."""
    global _JWT_KEYRING_CACHE
    if env is not None:
        return _parse_jwt_keyring_raw(
            (env.get("HQ_JWT_KEYS") or "").strip(),
            (env.get("HQ_JWT_SECRET") or "").strip(),
        )
    raw_keys = (os.environ.get("HQ_JWT_KEYS") or "").strip()
    raw_single = (os.environ.get("HQ_JWT_SECRET") or "").strip()
    cache_tag = (raw_keys, raw_single)
    if _JWT_KEYRING_CACHE is not None and _JWT_KEYRING_CACHE[0] == cache_tag:
        return _JWT_KEYRING_CACHE[1]
    parsed = _parse_jwt_keyring_raw(raw_keys, raw_single)
    _JWT_KEYRING_CACHE = (cache_tag, parsed)
    return parsed


def _is_prod(env: Mapping[str, str] | None = None) -> bool:
    src = env if env is not None else os.environ
    return (src.get("HQ_PROFILE") or "").strip() == "prod"


@dataclass(frozen=True)
class ResolvedIdentity:
    """Verified identity extracted from trusted headers or JWT claims."""

    uid: str | None = None
    jti: str | None = None


def _verify_hs256(parts: list[str], secret: bytes) -> bool:
    signing_input = f"{parts[0]}.{parts[1]}".encode("ascii")
    expected = hmac.new(secret, signing_input, hashlib.sha256).digest()
    try:
        got = _b64url_decode(parts[2])
    except (ValueError, binascii.Error):
        return False
    return hmac.compare_digest(expected, got)


def parse_jwt_claims(
    token: str,
    secret: bytes | None = None,
    now: float | None = None,
    *,
    keyring: dict[str, bytes] | None = None,
    require_signature: bool = False,
) -> ResolvedIdentity | None:
    """Parse a Bearer JWT, requiring ``typ="access"`` and verifying HS256 when keys are configured."""
    if not token:
        return None
    parts = token.strip().split(".")
    if len(parts) != 3:
        return None
    try:
        header = json.loads(_b64url_decode(parts[0]))
        payload = json.loads(_b64url_decode(parts[1]))
    except (ValueError, binascii.Error, UnicodeDecodeError):
        return None
    if not isinstance(header, dict) or not isinstance(payload, dict):
        return None

    selected_secrets: list[bytes] = []
    if secret is not None:
        selected_secrets = [secret]
    elif keyring:
        kid = header.get("kid")
        if isinstance(kid, str) and kid.strip():
            matched = keyring.get(kid.strip())
            if matched is None:
                return None
            selected_secrets = [matched]
        else:
            selected_secrets = list(keyring.values())

    if selected_secrets:
        if str(header.get("alg", "")).upper() != "HS256":
            return None
        if not any(_verify_hs256(parts, k) for k in selected_secrets):
            return None
    elif require_signature:
        return None

    if payload.get("typ") != "access":
        return None
    exp = payload.get("exp")
    if isinstance(exp, (int, float)) and exp > 0:
        if (now if now is not None else time.time()) >= exp:
            return None
    uid = _valid_uid(payload.get("uid"))
    if uid is None:
        return None
    return ResolvedIdentity(uid=uid, jti=_valid_jti(payload.get("jti")))


def parse_jwt_uid(
    token: str,
    secret: bytes | None = None,
    now: float | None = None,
    *,
    keyring: dict[str, bytes] | None = None,
    require_signature: bool = False,
) -> str | None:
    """Return the validated ``uid`` claim from a JWT, or ``None`` if invalid."""
    claims = parse_jwt_claims(
        token,
        secret,
        now,
        keyring=keyring,
        require_signature=require_signature,
    )
    return claims.uid if claims is not None else None


def resolve_identity(headers: Any, peer_host: str | None, cfg: TrustedProxyConfig) -> ResolvedIdentity:
    """Resolve user identity only when the direct peer is in ``cfg``.

    In ``prod`` profile, unsigned JWTs are always rejected (fail-closed).
    """
    if not cfg.is_trusted(peer_host):
        return ResolvedIdentity()
    header_name = os.environ.get("HQ_USER_HEADER", "X-User-Id").strip() or "X-User-Id"
    uid = _valid_uid(_get_header(headers, header_name))

    claims: ResolvedIdentity | None = None
    auth = _get_header(headers, "Authorization")
    if auth.lower().startswith("bearer "):
        keyring = parse_jwt_keyring()
        claims = parse_jwt_claims(
            auth[7:].strip(),
            keyring=keyring or None,
            require_signature=_is_prod(),
        )

    if uid:
        jti = claims.jti if (claims is not None and claims.uid == uid) else None
        return ResolvedIdentity(uid=uid, jti=jti)
    return claims or ResolvedIdentity()


def resolve_user_id(headers: Any, peer_host: str | None, cfg: TrustedProxyConfig) -> str | None:
    """Convenience wrapper returning only the resolved ``uid``."""
    return resolve_identity(headers, peer_host, cfg).uid


async def identity_revoked(rdb: Any, uid: str | None, jti: str | None) -> bool:
    """Return True if the access token ``jti`` or deleted user ``uid`` is flagged in Redis."""
    if rdb is None:
        return False
    keys: list[str] = []
    if jti:
        keys.append(f"revoke:access:{jti}")
    if uid:
        keys.append(f"auth:deleted:{uid}")
    if not keys:
        return False
    try:
        return bool(await rdb.exists(*keys))
    except Exception:  # noqa: BLE001 keep serving if revocation cache is unreachable
        return False
