"""Shared PostgreSQL connection helper with unified environment defaults."""
from __future__ import annotations

import os
from collections.abc import Mapping
from typing import Any


def pg_params(
    env: Mapping[str, str] | None = None,
    *,
    require_password: bool = False,
) -> dict[str, Any]:
    """Resolve PostgreSQL connection parameters from ``HQ_PG_*`` or ``PG*`` env vars."""
    src = env if env is not None else os.environ
    host = (src.get("HQ_PG_HOST") or src.get("PGHOST") or "127.0.0.1").strip()
    port = int((src.get("HQ_PG_PORT") or src.get("PGPORT") or "23001").strip())
    user = (src.get("HQ_PG_USER") or src.get("PGUSER") or "hqpush").strip()
    password = src.get("HQ_PG_PASSWORD") or src.get("PGPASSWORD") or ("" if require_password else "hqpush")
    if require_password and not password:
        raise RuntimeError("HQ_PG_PASSWORD (or PGPASSWORD) is required")
    dbname = (src.get("HQ_PG_DB") or src.get("PGDATABASE") or "hqpush").strip()
    return {
        "host": host,
        "port": port,
        "user": user,
        "password": password,
        "dbname": dbname,
    }


def pg_connect(
    *,
    autocommit: bool = False,
    require_password: bool = False,
    env: Mapping[str, str] | None = None,
) -> Any:
    """Open a synchronous ``psycopg`` connection using unified defaults."""
    import psycopg

    params = pg_params(env, require_password=require_password)
    return psycopg.connect(**params, autocommit=autocommit)
