#!/usr/bin/env python3
"""死信与失败投递重放工具（收口 docs/12 死信重放尾项 & docs/14 P3-3）。

支持两类受控重放（默认 --dry-run 仅预览，需显式 --apply 才落库）：
1. outbox：将 MySQL outbox_event 中 FAILED/DEAD 记录重置为 PENDING + retry_count=0，交 outbox-publisher 重推 rule_bcast；
2. radar：扫描 radar_trigger_log 中 delivered=0 的记录并打印详情（重放可走 REST POST /api/v1/radars/{id}/logs/{logId}/replay）。

用法：
  python3 scripts/ops/replay_dlq.py --mode outbox --limit 50 --dry-run
  python3 scripts/ops/replay_dlq.py --mode outbox --limit 50 --apply
"""
from __future__ import annotations

import argparse
import os
import sys

import pymysql


def connect_mysql():
    return pymysql.connect(
        host=os.environ.get("HQ_MYSQL_HOST", "127.0.0.1"),
        port=int(os.environ.get("HQ_MYSQL_PORT", "23001")),
        user=os.environ.get("HQ_MYSQL_USER", "hqpush"),
        password=os.environ.get("HQ_MYSQL_PASSWORD", "hqpush"),
        database=os.environ.get("HQ_MYSQL_DB", "hqpush"),
        charset="utf8mb4",
    )


def replay_outbox(conn, limit: int, apply: bool) -> int:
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
            f"UPDATE outbox_event SET status='PENDING', retry_count=0, next_retry_at=NOW(3) WHERE id IN ({ph})",
            tuple(ids),
        )
        conn.commit()
        print(f"[outbox] requeued {cur.rowcount} rows -> PENDING")
        return cur.rowcount


def inspect_radar_failures(conn, limit: int) -> int:
    with conn.cursor() as cur:
        cur.execute(
            "SELECT id, radar_id, user_id, channel, COALESCE(status_code, 0), COALESCE(error_msg, ''), triggered_at "
            "FROM radar_trigger_log WHERE delivered = 0 ORDER BY id DESC LIMIT %s",
            (limit,),
        )
        rows = cur.fetchall()
        print(f"[radar] found {len(rows)} failed hook deliveries (limit={limit})")
        for r in rows:
            print(f"  log_id={r[0]} radar_id={r[1]} uid={r[2]} ch={r[3]} http={r[4]} at={r[6]} err={r[5][:80]}")
        return len(rows)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--mode", choices=["outbox", "radar"], default="outbox")
    ap.add_argument("--limit", type=int, default=50)
    ap.add_argument("--apply", action="store_true", help="真正执行状态重置（默认仅 dry-run 预览）")
    args = ap.parse_args()

    conn = connect_mysql()
    try:
        if args.mode == "outbox":
            replay_outbox(conn, max(1, min(args.limit, 1000)), args.apply)
        else:
            inspect_radar_failures(conn, max(1, min(args.limit, 1000)))
    finally:
        conn.close()
    return 0


if __name__ == "__main__":
    sys.exit(main())
