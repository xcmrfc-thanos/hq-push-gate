"""Channel credential encryption (AES-256-GCM, format ``v1:<kid>:<base64(nonce||ct||tag)>``).

Master keys are read strictly from ``HQ_MASTER_KEYS="k1=<hex64>[,k0=<hex64>...]"``;
the first entry encrypts new values while all entries are accepted for decryption.
"""
from __future__ import annotations

import base64
import ipaddress
import os
import secrets as _secrets
from collections.abc import Mapping
from urllib.parse import urlparse

from cryptography.hazmat.primitives.ciphers.aead import AESGCM

_PREFIX = "v1"
_NONCE_LEN = 12
_MASTER_KEYS_CACHE: tuple[str, dict[str, bytes]] | None = None


class SecretError(RuntimeError):
    """Raised on missing/invalid master keys, bad ciphertext, or unsafe base URL."""


def _parse_master_keys(raw: str) -> dict[str, bytes]:
    if not raw:
        raise SecretError("HQ_MASTER_KEYS not configured")
    keys: dict[str, bytes] = {}
    for part in raw.split(","):
        part = part.strip()
        if not part:
            continue
        kid, sep, hexkey = part.partition("=")
        if not sep:
            raise SecretError(f"master key entry must use kid=<hex64> format: {part!r}")
        kid = kid.strip()
        if not kid:
            raise SecretError("master key kid must not be empty")
        try:
            key = bytes.fromhex(hexkey.strip())
        except ValueError as exc:
            raise SecretError(f"master key {kid} is not valid hex") from exc
        if len(key) != 32:
            raise SecretError(f"master key {kid} must be 32-byte hex64")
        keys[kid] = key
    if not keys:
        raise SecretError("no master key parsed from HQ_MASTER_KEYS")
    return keys


def load_keys(env: Mapping[str, str] | None = None) -> dict[str, bytes]:
    """Parse ``HQ_MASTER_KEYS`` into an ordered ``{kid: 32-byte key}`` mapping (cached for env)."""
    global _MASTER_KEYS_CACHE
    if env is not None:
        return _parse_master_keys((env.get("HQ_MASTER_KEYS") or "").strip())
    raw = (os.environ.get("HQ_MASTER_KEYS") or "").strip()
    if _MASTER_KEYS_CACHE is not None and _MASTER_KEYS_CACHE[0] == raw:
        return _MASTER_KEYS_CACHE[1]
    parsed = _parse_master_keys(raw)
    _MASTER_KEYS_CACHE = (raw, parsed)
    return parsed


def encrypt(plaintext: str, keys: dict[str, bytes] | None = None) -> str:
    """Encrypt plaintext using the primary master key with AAD bound to ``kid``."""
    ks = keys if keys is not None else load_keys()
    kid, key = next(iter(ks.items()))
    nonce = _secrets.token_bytes(_NONCE_LEN)
    ct = AESGCM(key).encrypt(nonce, plaintext.encode("utf-8"), kid.encode("utf-8"))
    b64 = base64.urlsafe_b64encode(nonce + ct).decode("ascii")
    return f"{_PREFIX}:{kid}:{b64}"


def decrypt(token: str, keys: dict[str, bytes] | None = None) -> str:
    """Decrypt a ``v1:<kid>:<payload>`` ciphertext token."""
    ks = keys if keys is not None else load_keys()
    parts = token.split(":", 2)
    if len(parts) != 3 or parts[0] != _PREFIX:
        raise SecretError("bad token format")
    _, kid, b64 = parts
    key = ks.get(kid)
    if key is None:
        raise SecretError(f"unknown kid {kid}")
    try:
        blob = base64.urlsafe_b64decode(b64.encode("ascii"))
        if len(blob) <= _NONCE_LEN:
            raise ValueError("blob too short")
        pt = AESGCM(key).decrypt(blob[:_NONCE_LEN], blob[_NONCE_LEN:], kid.encode("utf-8"))
    except SecretError:
        raise
    except Exception as exc:
        raise SecretError("decrypt failed") from exc
    return pt.decode("utf-8")


def mask_secret(secret: str) -> str:
    """Mask a secret for logs and responses (``sk-***last4``)."""
    if len(secret) <= 8:
        return "***"
    return f"{secret[:3]}***{secret[-4:]}"


def validate_base_url(url: str, allow_private: bool = False) -> str:
    """Validate an HTTP(S) base URL with structural SSRF checks."""
    u = urlparse((url or "").strip())
    if u.scheme not in ("http", "https") or not u.netloc:
        raise SecretError(f"base_url must be absolute http/https: {url!r}")
    host = (u.hostname or "").lower()
    if not host:
        raise SecretError(f"base_url host rejected: {url}")
    if allow_private:
        return u.geturl().rstrip("/")
    if host == "localhost" or host.endswith(".localhost") or host.endswith(".local"):
        raise SecretError(f"base_url host rejected: {url}")
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        return u.geturl().rstrip("/")
    if not ip.is_global:
        raise SecretError(f"base_url private/reserved address rejected: {url}")
    return u.geturl().rstrip("/")
