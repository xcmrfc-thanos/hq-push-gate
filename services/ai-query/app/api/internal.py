"""Internal admin API for LLM provider/model CRUD and few-shot curation (X-Internal-Token)."""
from __future__ import annotations

import hmac
import json
import os
from typing import Any
from uuid import UUID

import psycopg
from fastapi import APIRouter, Request
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field

from ..domain.condition import UnknownResult, parse_condition, to_json
from ..infrastructure.secrets import SecretError, encrypt, mask_secret, validate_base_url

router = APIRouter(prefix="/internal/v1/llm")
fewshot_router = APIRouter(prefix="/internal/v1/fewshot")

_MODEL_TYPES = ("chat", "embedding", "image")


def _guard(request: Request) -> tuple[bool, int]:
    """Validate ``X-Internal-Token`` in constant time; fail-closed when unset."""
    expected = os.environ.get("INTERNAL_TOKEN", "").strip()
    if not expected:
        return False, 40301
    got = request.headers.get("x-internal-token", "")
    return hmac.compare_digest(expected.encode("utf-8"), got.encode("utf-8")), 40103


def _pool(request: Request) -> Any:
    return getattr(request.app.state, "pool", None)


def _repo(request: Request) -> Any:
    return request.app.state.repo


def _err(code: int, msg: str, http: int) -> JSONResponse:
    return JSONResponse({"code": code, "msg": msg}, status_code=http)


@router.get("/providers")
async def list_providers(request: Request) -> Any:
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    pool = _pool(request)
    if pool is None:
        return _err(50310, "postgres pool disabled", 503)
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(
                "SELECT id::text, name, base_url, api_key_enc, extra, enabled FROM llm_provider ORDER BY id"
            )
            providers = [
                {
                    "id": r[0],
                    "name": r[1],
                    "base_url": r[2],
                    "api_key": mask_secret(r[3].split(":", 2)[-1] if r[3] else ""),
                    "extra": r[4],
                    "enabled": bool(r[5]),
                }
                for r in await cur.fetchall()
            ]
            await cur.execute(
                "SELECT id::text, provider_id::text, model_id, model_name, model_type, weight, max_tokens, enabled "
                "FROM llm_model ORDER BY provider_id, id"
            )
            models = [
                {
                    "id": r[0],
                    "provider_id": r[1],
                    "model_id": r[2],
                    "model_name": r[3],
                    "model_type": r[4],
                    "weight": r[5],
                    "max_tokens": r[6],
                    "enabled": bool(r[7]),
                }
                for r in await cur.fetchall()
            ]
    return {"code": 0, "msg": "ok", "data": {"providers": providers, "models": models}}


class ProviderReq(BaseModel):
    name: str = Field(min_length=1, max_length=64)
    base_url: str = Field(min_length=8, max_length=256)
    api_key: str = Field(min_length=1, max_length=256)
    extra: dict[str, Any] | None = None
    enabled: bool = True


@router.post("/providers")
async def create_provider(req: ProviderReq, request: Request) -> Any:
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    pool = _pool(request)
    if pool is None:
        return _err(50310, "postgres pool disabled", 503)
    try:
        base_url = validate_base_url(req.base_url, allow_private=True)
        enc = encrypt(req.api_key)
    except SecretError as exc:
        return _err(40010, str(exc), 400)
    extra_json = json.dumps(req.extra, ensure_ascii=False) if req.extra else None
    try:
        async with pool.connection() as conn:
            async with conn.cursor() as cur:
                await cur.execute(
                    "INSERT INTO llm_provider (name, base_url, api_key_enc, extra, enabled) "
                    "VALUES (%s,%s,%s,%s,%s) RETURNING id::text",
                    (req.name, base_url, enc, extra_json, req.enabled),
                )
                row = await cur.fetchone()
                next_id = row[0]
    except psycopg.errors.UniqueViolation:
        return _err(40902, f"provider exists: {req.name}", 409)
    _repo(request).invalidate()
    return {"code": 0, "msg": "ok", "data": {"id": next_id, "name": req.name}}


class ProviderPatch(BaseModel):
    base_url: str | None = None
    api_key: str | None = None
    extra: dict[str, Any] | None = None
    enabled: bool | None = None


@router.put("/providers/{provider_id}")
async def update_provider(provider_id: UUID, req: ProviderPatch, request: Request) -> Any:
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    pool = _pool(request)
    if pool is None:
        return _err(50310, "postgres pool disabled", 503)
    sets: list[str] = []
    args: list[Any] = []
    try:
        if req.base_url is not None:
            sets.append("base_url=%s")
            args.append(validate_base_url(req.base_url, allow_private=True))
        if req.api_key is not None:
            sets.append("api_key_enc=%s")
            args.append(encrypt(req.api_key))
        if req.extra is not None:
            sets.append("extra=%s")
            args.append(json.dumps(req.extra, ensure_ascii=False))
    except SecretError as exc:
        return _err(40010, str(exc), 400)
    if req.enabled is not None:
        sets.append("enabled=%s")
        args.append(req.enabled)
    if not sets:
        return _err(40010, "nothing to update", 400)
    args.append(provider_id)
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(f"UPDATE llm_provider SET {', '.join(sets)} WHERE id=%s", args)
            n = cur.rowcount
    if n == 0:
        return _err(40401, "provider not found", 404)
    _repo(request).invalidate()
    return {"code": 0, "msg": "ok"}


class ModelReq(BaseModel):
    provider_id: UUID
    model_id: str = Field(min_length=1, max_length=128)
    model_name: str = Field(min_length=1, max_length=128)
    model_type: str = Field(default="chat")
    weight: int = Field(default=1, ge=1, le=100)
    max_tokens: int = Field(default=2048, ge=64, le=32768)
    enabled: bool = True


@router.post("/models")
async def create_model(req: ModelReq, request: Request) -> Any:
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    pool = _pool(request)
    if pool is None:
        return _err(50310, "postgres pool disabled", 503)
    if req.model_type not in _MODEL_TYPES:
        return _err(40010, f"model_type must be one of {_MODEL_TYPES}", 400)
    try:
        async with pool.connection() as conn:
            async with conn.cursor() as cur:
                await cur.execute("SELECT 1 FROM llm_provider WHERE id=%s", (req.provider_id,))
                if not await cur.fetchone():
                    return _err(40401, "provider not found", 404)
                await cur.execute(
                    "INSERT INTO llm_model (provider_id, model_id, model_name, model_type, "
                    "weight, max_tokens, enabled) VALUES (%s,%s,%s,%s,%s,%s,%s) RETURNING id::text",
                    (
                        req.provider_id,
                        req.model_id,
                        req.model_name,
                        req.model_type,
                        req.weight,
                        req.max_tokens,
                        req.enabled,
                    ),
                )
                row = await cur.fetchone()
                next_id = row[0]
    except psycopg.errors.UniqueViolation:
        return _err(40902, f"model exists: {req.model_id}", 409)
    _repo(request).invalidate()
    return {"code": 0, "msg": "ok", "data": {"id": next_id}}


class ModelPatch(BaseModel):
    model_name: str | None = None
    weight: int | None = Field(default=None, ge=1, le=100)
    enabled: bool | None = None


@router.put("/models/{model_id}")
async def update_model(model_id: UUID, req: ModelPatch, request: Request) -> Any:
    ok, code = _guard(request)
    if not ok:
        return _err(code, "unauthorized", 401 if code == 40103 else 403)
    pool = _pool(request)
    if pool is None:
        return _err(50310, "postgres pool disabled", 503)
    sets: list[str] = []
    args: list[Any] = []
    if req.model_name is not None:
        sets.append("model_name=%s")
        args.append(req.model_name)
    if req.weight is not None:
        sets.append("weight=%s")
        args.append(req.weight)
    if req.enabled is not None:
        sets.append("enabled=%s")
        args.append(req.enabled)
    if not sets:
        return _err(40010, "nothing to update", 400)
    args.append(model_id)
    async with pool.connection() as conn:
        async with conn.cursor() as cur:
            await cur.execute(f"UPDATE llm_model SET {', '.join(sets)} WHERE id=%s", args)
            n = cur.rowcount
    if n == 0:
        return _err(40401, "model not found", 404)
    _repo(request).invalidate()
    return {"code": 0, "msg": "ok"}


def _fs(request: Request) -> Any:
    return getattr(request.app.state, "fewshots", None)


def _guarded_pool(request: Request) -> tuple[Any, JSONResponse | None]:
    ok, code = _guard(request)
    if not ok:
        return None, _err(code, "unauthorized", 401 if code == 40103 else 403)
    if _pool(request) is None:
        return None, _err(50310, "postgres pool disabled", 503)
    return _fs(request), None


@fewshot_router.get("")
async def list_fewshot(request: Request, status: str | None = None, limit: int = 100) -> Any:
    fs, err = _guarded_pool(request)
    if err is not None:
        return err
    rows = await fs.list_page(status, limit=min(max(limit, 1), 500))
    return {"code": 0, "msg": "ok", "data": {"samples": rows}}


@fewshot_router.get("/stats")
async def fewshot_stats(request: Request) -> Any:
    fs, err = _guarded_pool(request)
    if err is not None:
        return err
    return {"code": 0, "msg": "ok", "data": {"counts": await fs.stats()}}


class FewshotPatch(BaseModel):
    status: str | None = Field(default=None, pattern="^(ACTIVE|PENDING|REJECTED)$")
    condition_json: str | None = None


@fewshot_router.patch("/{sample_id}")
async def patch_fewshot(sample_id: UUID, req: FewshotPatch, request: Request) -> Any:
    fs, err = _guarded_pool(request)
    if err is not None:
        return err
    if req.status is None and req.condition_json is None:
        return _err(40010, "nothing to update", 400)
    updated = False
    if req.condition_json is not None:
        try:
            parsed = parse_condition(req.condition_json)
        except ValueError as exc:
            return _err(40010, f"condition_json rejected by whitelist: {exc}", 400)
        if isinstance(parsed, UnknownResult):
            return _err(40010, "condition_json must not be UNKNOWN", 400)
        if not await fs.set_condition(sample_id, to_json(parsed)):
            return _err(40401, "fewshot sample not found", 404)
        updated = True
    if req.status is not None:
        if not await fs.set_status(sample_id, req.status):
            return _err(40401, "fewshot sample not found", 404)
        updated = True
    if not updated:
        return _err(40401, "fewshot sample not found", 404)
    return {"code": 0, "msg": "ok"}
