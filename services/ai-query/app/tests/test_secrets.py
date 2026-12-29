"""Unit tests for AES-256-GCM secrets management with strict HQ_MASTER_KEYS."""
from __future__ import annotations

import os

import pytest

from app.infrastructure.secrets import (
    SecretError,
    decrypt,
    encrypt,
    load_keys,
    mask_secret,
    validate_base_url,
)


def _keys(kid: str = "k1") -> dict[str, bytes]:
    return {kid: os.urandom(32)}


def test_roundtrip_rotation_tamper_and_kid_binding():
    k1, k0 = _keys("k1"), _keys("k0")
    both = {**k1, **k0}
    token = encrypt("sk-abc123", k1)
    assert decrypt(token, k1) == "sk-abc123"
    assert decrypt(encrypt("old", k0), both) == "old"
    assert encrypt("new", both).split(":")[1] == "k1"

    bad = token[:-4] + ("AAAA" if not token.endswith("AAAA") else "BBBB")
    with pytest.raises(SecretError):
        decrypt(bad, k1)
    with pytest.raises(SecretError):
        decrypt(token.replace(":k1:", ":k2:", 1), {**k1, "k2": os.urandom(32)})


def test_load_keys_requires_hq_master_keys_strictly():
    hexkey = os.urandom(32).hex()
    assert list(load_keys({"HQ_MASTER_KEYS": f"k2={hexkey}"})) == ["k2"]
    with pytest.raises(SecretError):
        load_keys({})
    with pytest.raises(SecretError):
        load_keys({"HQ_MASTER_KEY": hexkey})
    with pytest.raises(SecretError):
        load_keys({"HQ_MASTER_KEYS": hexkey})
    with pytest.raises(SecretError):
        load_keys({"HQ_MASTER_KEYS": "k1=ab_cd"})


def test_mask_and_validate_base_url():
    assert mask_secret("sk-1234567890abcdef") == "sk-***cdef"
    assert mask_secret("short") == "***"
    assert validate_base_url("https://ark.cn-beijing.volces.com/api/coding/v3/") == (
        "https://ark.cn-beijing.volces.com/api/coding/v3"
    )
    for bad in ("ftp://x.com", "http://localhost:8080/v1", "https://127.0.0.1/v1", "https://10.1.2.3"):
        with pytest.raises(SecretError):
            validate_base_url(bad)
    assert validate_base_url("http://10.0.0.5:3000", allow_private=True) == "http://10.0.0.5:3000"
