#!/usr/bin/env python3
"""Compatibility shim delegating backfill network guards to ``scripts._lib``."""
from __future__ import annotations

import sys
from pathlib import Path
from typing import Any

_SCRIPTS_DIR = Path(__file__).resolve().parents[1]
if str(_SCRIPTS_DIR.parent) not in sys.path:
    sys.path.insert(0, str(_SCRIPTS_DIR.parent))

from scripts._lib.ck import (  # noqa: E402
    ClickHouseSecurityError,
    ck_insert_body,
    ck_post_query,
)
from scripts._lib.eastmoney import (  # noqa: E402
    USER_AGENT,
    SecurityError,
    external_get_json,
    external_get_json_multi,
)

__all__ = [
    "USER_AGENT",
    "SecurityError",
    "external_get_json",
    "external_get_json_multi",
    "local_ck_insert",
    "local_ck_query",
]


def local_ck_insert(
    base_url: str,
    query: str,
    body: str,
    timeout: int = 30,
    *,
    allow_cluster: bool | None = None,
) -> None:
    """Insert body payload into ClickHouse using header-based Basic Auth."""
    try:
        ck_insert_body(base_url, query, body, timeout=timeout, allow_cluster=allow_cluster)
    except ClickHouseSecurityError as exc:
        raise SecurityError(str(exc)) from exc


def local_ck_query(
    base_url: str,
    params: dict[str, str],
    timeout: int = 30,
    *,
    allow_cluster: bool | None = None,
) -> Any:
    """Execute a parameterized ClickHouse query via POST multipart/form-data."""
    sql = params.get("query", "")
    bind_params = {k[6:]: v for k, v in params.items() if k.startswith("param_")}
    try:
        return ck_post_query(
            base_url,
            sql,
            bind_params,
            timeout=timeout,
            allow_cluster=allow_cluster,
        )
    except ClickHouseSecurityError as exc:
        raise SecurityError(str(exc)) from exc
