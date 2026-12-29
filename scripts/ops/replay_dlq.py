#!/usr/bin/env python3
"""Controlled DLQ and failed delivery inspection/replay tool.

Defaults to ``--dry-run``; pass ``--apply`` to requeue failed/dead outbox events.

Usage:
  python3 scripts/ops/replay_dlq.py --mode outbox --limit 50 --dry-run
  python3 scripts/ops/replay_dlq.py --mode outbox --limit 50 --apply
  python3 scripts/ops/replay_dlq.py --mode radar --limit 50
"""
from __future__ import annotations

import argparse
import sys
from pathlib import Path
from typing import Any

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.pg import pg_connect  # noqa: E402


def replay_outbox(conn: Any, limit: int, apply: bool) -> int:
    """List (and optionally requeue) FAILED/DEAD rows in ``outbox_event``."""
    with conn.cursor() as cur:
        cur.execute(
            "SELECT id, aggregate_id, event_type, status, retry_count, COALESCE(last_error, '') "
            "FROM outbox_event WHERE status IN ('FAILED', 'DEAD') ORDER BY id ASC LIMIT %s",
            (limit,),
        )
        rows = cur.fetchall()
        print(f"[outbox] found {len(rows)} failed/dead rows (limit={limit})")
        for r in rows:
            print(f"  id={r[0]} agg={r[1]} type={r[2]} status={r[3]} retries={r[4]} err={r[5][:80]}")
        if not apply or not rows:
            return len(rows)
        ids = [r[0] for r in rows]
        ph = ",".join(["%s"] * len(ids))
        cur.execute(
            f"UPDATE outbox_event SET status='PENDING', retry_count=0, next_retry_at=NOW() WHERE id IN ({ph})",
            tuple(ids),
        )
        conn.commit()
        print(f"[outbox] requeued {cur.rowcount} rows -> PENDING")
        return int(cur.rowcount)


def inspect_radar_failures(conn: Any, limit: int) -> int:
    """List undelivered rows in ``radar_trigger_log``."""
    with conn.cursor() as cur:
        cur.execute(
            "SELECT id, radar_id, user_id, channel, COALESCE(status_code, 0), COALESCE(error_msg, ''), triggered_at "
            "FROM radar_trigger_log WHERE delivered = FALSE ORDER BY id DESC LIMIT %s",
            (limit,),
        )
        rows = cur.fetchall()
        print(f"[radar] found {len(rows)} failed hook deliveries (limit={limit})")
        for r in rows:
            print(f"  log_id={r[0]} radar_id={r[1]} uid={r[2]} ch={r[3]} http={r[4]} at={r[6]} err={r[5][:80]}")
        return len(rows)


def build_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(description="Inspect and replay failed outbox/radar deliveries.")
    ap.add_argument("--mode", choices=["outbox", "radar"], default="outbox")
    ap.add_argument("--limit", type=int, default=50)
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", dest="apply", action="store_false", help="Preview only (default)")
    mode.add_argument("--apply", dest="apply", action="store_true", help="Requeue outbox rows to PENDING")
    ap.set_defaults(apply=False)
    return ap


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    conn = pg_connect()
    try:
        limit = max(1, min(args.limit, 1000))
        if args.mode == "outbox":
            replay_outbox(conn, limit, bool(args.apply))
        else:
            inspect_radar_failures(conn, limit)
    finally:
        conn.close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
