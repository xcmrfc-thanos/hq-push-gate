#!/usr/bin/env python3
"""Seed encrypted LLM provider and model records into PostgreSQL.

Usage:
  HQ_MASTER_KEYS=... python3 scripts/seed/seed_llm.py --env-file .env
  HQ_MASTER_KEYS=... python3 scripts/seed/seed_llm.py --providers-file scripts/seed/providers.json
  HQ_MASTER_KEYS=... python3 scripts/seed/seed_llm.py --verify

Env:
  HQ_MASTER_KEYS (required, ``k1=<hex64>[,k0=<hex64>...]``)
  HQ_PG_HOST/PORT/USER/PASSWORD/DB (or PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE; password required)
"""
from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path
from typing import Any

_REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(_REPO_ROOT))
sys.path.insert(0, str(_REPO_ROOT / "services" / "ai-query"))

from app.infrastructure.secrets import (  # noqa: E402
    SecretError,
    decrypt,
    encrypt,
    load_keys,
    mask_secret,
    validate_base_url,
)

from scripts._lib.pg import pg_connect  # noqa: E402

_TYPES = ("chat", "embedding", "image")

_PFX = "LLM_"
ENV_PROVIDER = _PFX + "PROVIDER"
ENV_BASE_URL = _PFX + "BASE_URL"
ENV_TOKEN = _PFX + "API_KEY"
ENV_MODEL_ID = _PFX + "MODEL"
ENV_USER_AGENT = _PFX + "USER_AGENT"
ENV_THINKING = _PFX + "THINKING"


def _load_cfg(path: Path) -> dict[str, str]:
    file_cfg: dict[str, str] = {}
    if path.exists():
        for line in path.read_text(encoding="utf-8").splitlines():
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, _, v = line.partition("=")
            file_cfg[k.strip()] = v.strip().strip('"')
    return {**file_cfg, **{k: v for k, v in os.environ.items() if v.strip()}}


def seed_env_file(cur: Any, path: Path) -> None:
    """Seed a single provider/model from an env file plus process environment overrides."""
    cfg = _load_cfg(path)
    name = cfg.get(ENV_PROVIDER, "default").strip() or "default"
    base_url = validate_base_url(cfg.get(ENV_BASE_URL, "").strip(), allow_private=True)
    token = cfg.get(ENV_TOKEN, "").strip()
    model_id = cfg.get(ENV_MODEL_ID, "").strip()
    if not (base_url and token and model_id):
        sys.exit("env file missing required LLM_* entries")
    extra: dict[str, Any] = {}
    if name == "ark":
        extra["thinking"] = cfg.get(ENV_THINKING, "true").lower() != "false"
    if cfg.get(ENV_USER_AGENT):
        extra["user_agent"] = cfg[ENV_USER_AGENT]
    extra_json = json.dumps(extra, ensure_ascii=False) if extra else None
    enc = encrypt(token)

    cur.execute(
        "INSERT INTO llm_provider (name, base_url, api_key_enc, extra, enabled) "
        "VALUES (%s, %s, %s, %s, %s) "
        "ON CONFLICT (name) DO UPDATE SET base_url = EXCLUDED.base_url, "
        "api_key_enc = EXCLUDED.api_key_enc, extra = EXCLUDED.extra, enabled = EXCLUDED.enabled "
        "RETURNING id",
        (name, base_url, enc, extra_json, True),
    )
    pid = cur.fetchone()[0]

    cur.execute(
        "INSERT INTO llm_model (provider_id, model_id, model_name, model_type, weight, max_tokens, enabled) "
        "VALUES (%s, %s, %s, %s, %s, %s, %s) "
        "ON CONFLICT (provider_id, model_id) DO UPDATE SET model_name = EXCLUDED.model_name, "
        "model_type = EXCLUDED.model_type, weight = EXCLUDED.weight, max_tokens = EXCLUDED.max_tokens, "
        "enabled = EXCLUDED.enabled RETURNING id",
        (pid, model_id, model_id, "chat", 1, 2048, True),
    )
    mid = cur.fetchone()[0]
    print(f"seeded provider id={pid} name={name}; model id={mid} model_id={model_id}")


def seed_providers_file(cur: Any, path: Path) -> None:
    """Seed one or more providers and models from a JSON array file."""
    items = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(items, list):
        sys.exit("providers file must be a JSON array")
    for item in items:
        name = str(item["name"])
        base_url = validate_base_url(str(item["base_url"]), allow_private=True)
        enc = encrypt(str(item["token"]))
        extra = item.get("extra")
        extra_json = json.dumps(extra, ensure_ascii=False) if extra else None
        enabled = bool(item.get("enabled", True))

        cur.execute(
            "INSERT INTO llm_provider (name, base_url, api_key_enc, extra, enabled) "
            "VALUES (%s, %s, %s, %s, %s) "
            "ON CONFLICT (name) DO UPDATE SET base_url = EXCLUDED.base_url, "
            "api_key_enc = EXCLUDED.api_key_enc, extra = EXCLUDED.extra, enabled = EXCLUDED.enabled "
            "RETURNING id",
            (name, base_url, enc, extra_json, enabled),
        )
        pid = cur.fetchone()[0]

        for m in item.get("models", []):
            model_id = str(m["model_id"])
            model_type = m.get("model_type", "chat")
            if model_type not in _TYPES:
                sys.exit("bad model_type: must be chat/embedding/image")
            weight = int(m.get("weight", 1))
            max_tokens = int(m.get("max_tokens", 2048))
            model_name = str(m.get("model_name", model_id))
            menabled = bool(m.get("enabled", True))
            cur.execute(
                "INSERT INTO llm_model (provider_id, model_id, model_name, model_type, "
                "weight, max_tokens, enabled) VALUES (%s, %s, %s, %s, %s, %s, %s) "
                "ON CONFLICT (provider_id, model_id) DO UPDATE SET model_name = EXCLUDED.model_name, "
                "model_type = EXCLUDED.model_type, weight = EXCLUDED.weight, max_tokens = EXCLUDED.max_tokens, "
                "enabled = EXCLUDED.enabled RETURNING id",
                (pid, model_id, model_name, model_type, weight, max_tokens, menabled),
            )
            mid = cur.fetchone()[0]
            print(f"seeded provider id={pid} name={name}; model id={mid} model_id={model_id}")


def verify(cur: Any) -> None:
    """Decrypt and print masked provider/model records."""
    cur.execute("SELECT id, name, base_url, api_key_enc, enabled FROM llm_provider ORDER BY id")
    print("== providers ==")
    for pid, name, base_url, enc, enabled in cur.fetchall():
        try:
            masked = mask_secret(decrypt(enc))
        except SecretError as exc:
            masked = f"<undecryptable: {exc}>"
        print(f"  [{pid}] {name} enabled={bool(enabled)} base={base_url} key={masked}")
    cur.execute(
        "SELECT id, provider_id, model_id, model_name, model_type, weight, enabled "
        "FROM llm_model ORDER BY id"
    )
    print("== models ==")
    for row in cur.fetchall():
        print(
            f"  [{row[0]}] provider={row[1]} {row[2]} ({row[4]}, w={row[5]}) enabled={bool(row[6])}  {row[3]}"
        )


def main() -> None:
    ap = argparse.ArgumentParser(description="Seed encrypted LLM providers and models into PostgreSQL.")
    ap.add_argument("--env-file", type=Path, default=None, help="Single-channel seed from env file")
    ap.add_argument("--providers-file", type=Path, default=None, help="Multi-channel seed JSON array")
    ap.add_argument("--verify", action="store_true", help="Decrypt and verify stored credentials")
    args = ap.parse_args()

    load_keys()
    try:
        conn = pg_connect(autocommit=True, require_password=True)
    except RuntimeError as exc:
        sys.exit(str(exc))
    try:
        with conn.cursor() as cur:
            if args.verify:
                verify(cur)
            elif args.providers_file:
                seed_providers_file(cur, args.providers_file)
            elif args.env_file:
                seed_env_file(cur, args.env_file)
            else:
                ap.print_help(sys.stderr)
                sys.exit(2)
    finally:
        conn.close()


if __name__ == "__main__":
    main()
