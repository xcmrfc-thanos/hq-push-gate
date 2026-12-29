"""OpenAI-compatible LLM transport layer (single-channel completion via os.environ)."""
from __future__ import annotations

import os
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Any

import httpx

from .tracing import current_traceparent

DEFAULT_USER_AGENT = "hq-push-gate/1.0.0"


@dataclass(frozen=True)
class Settings:
    """Environment-only LLM settings (no ``.env`` file loading in containers)."""

    base_url: str = ""
    api_key: str = ""
    model: str = ""
    provider: str = ""
    user_agent: str = DEFAULT_USER_AGENT
    thinking: bool | None = None

    @classmethod
    def from_env(cls, env: Mapping[str, str] | None = None) -> Settings:
        src = env if env is not None else os.environ
        provider = (src.get("LLM_PROVIDER") or "").strip()
        thinking: bool | None = None
        if provider == "ark":
            thinking = (src.get("LLM_THINKING") or "true").strip().lower() != "false"
        return cls(
            base_url=(src.get("LLM_BASE_URL") or "").strip().rstrip("/"),
            api_key=(src.get("LLM_API_KEY") or "").strip(),
            model=(src.get("LLM_MODEL") or "").strip(),
            provider=provider,
            user_agent=(src.get("LLM_USER_AGENT") or DEFAULT_USER_AGENT).strip() or DEFAULT_USER_AGENT,
            thinking=thinking,
        )


def llm_env(env: Mapping[str, str] | None = None) -> dict[str, str]:
    """Return all non-empty ``LLM_*`` variables from the environment."""
    src = env if env is not None else os.environ
    return {k: v for k, v in src.items() if k.startswith("LLM_") and v.strip()}


class LLMError(RuntimeError):
    """Raised on LLM network, upstream, or malformed response failures."""

    def __init__(self, msg: str, status: int = 0, retry_after: int = 0) -> None:
        super().__init__(msg)
        self.status = status
        self.retry_after = retry_after


@dataclass
class Channel:
    """Resolved LLM routing channel (provider x model)."""

    model_db_id: str
    name: str
    base_url: str
    api_key: str
    model_id: str
    weight: int = 1
    user_agent: str = DEFAULT_USER_AGENT
    thinking: bool | None = None
    max_tokens_cap: int = 2048


def channel_from_env(env: Mapping[str, str] | None = None) -> Channel | None:
    """Build a fallback single channel from ``LLM_*`` environment variables."""
    cfg = Settings.from_env(env)
    if not (cfg.base_url and cfg.api_key and cfg.model):
        return None
    return Channel(
        model_db_id="env",
        name=f"env:{cfg.provider or 'default'}",
        base_url=cfg.base_url,
        api_key=cfg.api_key,
        model_id=cfg.model,
        user_agent=cfg.user_agent,
        thinking=cfg.thinking,
    )


async def complete_once(
    http: httpx.AsyncClient,
    ch: Channel,
    system: str,
    user: str,
    max_tokens: int = 300,
) -> str:
    """Send a single chat/completions request and propagate W3C ``traceparent``."""
    body: dict[str, Any] = {
        "model": ch.model_id,
        "messages": [
            {"role": "system", "content": system},
            {"role": "user", "content": user},
        ],
        "max_tokens": max(16, min(max_tokens, ch.max_tokens_cap)),
        "temperature": 0,
    }
    if ch.thinking is not None:
        body["thinking"] = {"type": "enabled" if ch.thinking else "disabled"}
    headers = {"Authorization": f"Bearer {ch.api_key}", "User-Agent": ch.user_agent}
    traceparent = current_traceparent()
    if traceparent:
        headers["traceparent"] = traceparent
    try:
        resp = await http.post(
            f"{ch.base_url}/chat/completions",
            headers=headers,
            json=body,
        )
    except httpx.HTTPError as exc:
        raise LLMError(f"llm transport error: {exc}") from exc
    if resp.status_code != 200:
        raise LLMError(
            f"llm upstream {resp.status_code}: {resp.text[:200]}",
            status=resp.status_code,
        )
    try:
        data = resp.json()
    except ValueError as exc:
        raise LLMError(
            f"invalid llm response json: {resp.text[:200]}",
            status=resp.status_code,
        ) from exc
    try:
        content = data["choices"][0]["message"]["content"]
    except (KeyError, IndexError, TypeError) as exc:
        raise LLMError(f"bad llm response shape: {data}") from exc
    if not content:
        raise LLMError("empty llm content")
    return str(content)
