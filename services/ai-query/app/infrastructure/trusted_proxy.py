"""可信代理、客户端 IP 与用户身份解析（docs/13 §二 防滥用/第三方代理）。

安全口径：
- 只有直连对端属于 `HQ_TRUSTED_PROXIES`（IP/CIDR/主机名，逗号分隔；默认回环 127.0.0.1,::1）
  时才相信 `X-Forwarded-For`、用户身份头与 Authorization JWT；
- XFF 从右向左剥离可信代理，取第一个不可信地址作为客户端 IP（防客户端伪造首个值）；
- 用户身份优先取 `HQ_USER_HEADER`（默认 `X-User-Id`，由网关/biz-service 注入），否则解析
  Authorization Bearer JWT 的 `uid` claim（`HQ_JWT_SECRET` 配置时强制校验 HS256 签名与 exp，
  未配置时仅在可信代理来源下接受——由上游网关完成验签）。
"""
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
from dataclasses import dataclass

DEFAULT_TRUSTED_PROXIES = "127.0.0.1,::1"
_UID_RE = re.compile(r"^[A-Za-z0-9_-]{1,64}$")
_JTI_RE = re.compile(r"^[A-Za-z0-9._-]{1,128}$")
_IPNet = ipaddress.IPv4Network | ipaddress.IPv6Network


@dataclass(frozen=True)
class TrustedProxyConfig:
    networks: tuple[_IPNet, ...] = ()
    names: frozenset[str] = frozenset()

    @classmethod
    def from_env(cls, raw: str | None = None) -> "TrustedProxyConfig":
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
                nets.append(ipaddress.ip_network(f"{ip}/{'32' if ip.version == 4 else '128'}", strict=False))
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
    """解析客户端 IP。非可信直连对端一律忽略 XFF（返回直连对端）。"""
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
            # 畸形段不继续向左信任，返回当前最近的可信候选
            return candidate
        candidate = ip
        if not cfg.is_trusted(ip):
            return ip
    return candidate


def _get_header(headers, name: str) -> str:
    """大小写无关读取请求头（兼容 Starlette Headers 与普通 dict 单测）。"""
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


def _valid_uid(uid: str | None) -> str | None:
    if not uid:
        return None
    s = str(uid).strip()
    return s if _UID_RE.match(s) else None


def _b64url_decode(seg: str) -> bytes:
    pad = "=" * (-len(seg) % 4)
    return base64.urlsafe_b64decode(seg + pad)


@dataclass(frozen=True)
class ResolvedIdentity:
    """可信代理解析后的身份：uid 与可选 access token jti（用于吊销校验）。"""
    uid: str | None = None
    jti: str | None = None


def _valid_jti(jti) -> str | None:
    if not jti:
        return None
    s = str(jti).strip()
    return s if _JTI_RE.match(s) else None


def parse_jwt_claims(token: str, secret: bytes | None = None,
                     now: float | None = None) -> ResolvedIdentity | None:
    """解析 Authorization Bearer JWT；严格要求 typ == "access"，配置 secret 时校验 HS256 签名与 exp。"""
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
    if secret is not None:
        if str(header.get("alg", "")).upper() != "HS256":
            return None
        signing_input = f"{parts[0]}.{parts[1]}".encode("ascii")
        expected = hmac.new(secret, signing_input, hashlib.sha256).digest()
        try:
            got = _b64url_decode(parts[2])
        except (ValueError, binascii.Error):
            return None
        if not hmac.compare_digest(expected, got):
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


def parse_jwt_uid(token: str, secret: bytes | None = None, now: float | None = None) -> str | None:
    """解析 Authorization Bearer JWT 的 uid claim；配置 secret 时校验 HS256 签名/typ/exp。"""
    claims = parse_jwt_claims(token, secret, now)
    return claims.uid if claims is not None else None


def resolve_identity(headers, peer_host: str | None,
                     cfg: TrustedProxyConfig) -> ResolvedIdentity:
    """仅当直连对端可信时解析身份（身份头优先，同时从同请求 Bearer JWT 提取 jti 供吊销校验）。"""
    if not cfg.is_trusted(peer_host):
        return ResolvedIdentity()
    header_name = os.environ.get("HQ_USER_HEADER", "X-User-Id").strip() or "X-User-Id"
    raw_hdr = _get_header(headers, header_name)
    uid = _valid_uid(raw_hdr)

    claims: ResolvedIdentity | None = None
    auth = _get_header(headers, "Authorization")
    if auth.lower().startswith("bearer "):
        secret_env = os.environ.get("HQ_JWT_SECRET", "").strip()
        secret = secret_env.encode("utf-8") if secret_env else None
        if secret is not None or os.environ.get("AI_REQUIRE_JWT_SIG", "").strip() != "1":
            claims = parse_jwt_claims(auth[7:].strip(), secret)

    if uid:
        # APISIX 注入 X-User-Id 并透传 Authorization 时，若 JWT 归属同一 uid 则一并提取 jti 供 revoke:access:{jti} 校验
        jti = claims.jti if (claims is not None and claims.uid == uid) else None
        return ResolvedIdentity(uid=uid, jti=jti)
    return claims or ResolvedIdentity()


def resolve_user_id(headers, peer_host: str | None, cfg: TrustedProxyConfig) -> str | None:
    """仅当直连对端可信时解析用户身份（身份头优先，JWT uid claim 兜底）。"""
    return resolve_identity(headers, peer_host, cfg).uid


async def identity_revoked(rdb, uid: str | None, jti: str | None) -> bool:
    """检查 Redis 吊销/注销标记：revoke:access:{jti} 或 auth:deleted:{uid} 命中即拒绝。"""
    if rdb is None:
        return False
    keys: list[str] = []
    if jti:
        keys.append(f"revoke:access:{jti}")
    if uid:
        keys.append(f"auth:deleted:{uid}")
    for key in keys:
        try:
            if await rdb.exists(key):
                return True
        except Exception:  # noqa: BLE001 Redis 异常不阻断（可用性优先），后续业务仍受配额保护
            continue
    return False
