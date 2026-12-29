#!/usr/bin/env python3
"""Sync public A-share announcement metadata from Eastmoney into PostgreSQL ``symbol_event_daily``.

Classifies titles with deterministic keyword rules into objective event counts
and highlights (date, title, category) without subjective commentary or LLM calls.

Usage:
  python3 scripts/daily/sync_announcements.py --days 7 --dry-run
  python3 scripts/daily/sync_announcements.py --symbols 600519,000001 --days 7

Env:
  HQ_PG_HOST/PORT/USER/PASSWORD/DB (or PGHOST/PGPORT/PGUSER/PGPASSWORD/PGDATABASE)
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import sys
import time
import urllib.parse
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

_REPO_ROOT = Path(__file__).resolve().parents[2]
if str(_REPO_ROOT) not in sys.path:
    sys.path.insert(0, str(_REPO_ROOT))

from scripts._lib.eastmoney import external_get_json_multi  # noqa: E402
from scripts._lib.pg import pg_connect  # noqa: E402

SHANGHAI_TZ = ZoneInfo("Asia/Shanghai")
ALLOWED_HOSTS = {"np-anotice-stock.eastmoney.com"}
ANNOUNCE_URL = "https://np-anotice-stock.eastmoney.com/api/security/ann"
MAX_HIGHLIGHTS_PER_DAY = 20
MAX_TITLE_LEN = 120

POSITIVE_KEYWORDS: tuple[str, ...] = ("业绩预增", "回购", "增持", "分红", "派息", "权益分派")
NEGATIVE_KEYWORDS: tuple[str, ...] = (
    "减持", "问询函", "立案", "警示函", "退市", "ST风险", "*ST", "风险提示", "纪律处分", "监管函",
)

UPSERT_SQL = """
INSERT INTO symbol_event_daily (
  market, symbol, trade_date, event_count, positive_count, negative_count, neutral_count, highlights_json
)
VALUES (%s, %s, %s, %s, %s, %s, %s, %s::jsonb)
ON CONFLICT (market, symbol, trade_date) DO UPDATE SET
  event_count = EXCLUDED.event_count,
  positive_count = EXCLUDED.positive_count,
  negative_count = EXCLUDED.negative_count,
  neutral_count = EXCLUDED.neutral_count,
  highlights_json = EXCLUDED.highlights_json
"""


def classify_title(title: str) -> str:
    """Classify an announcement title deterministically as positive, negative, or neutral."""
    text = (title or "").strip()
    upper = text.upper()
    if any(kw.upper() in upper for kw in NEGATIVE_KEYWORDS):
        return "negative"
    if any(kw in text for kw in POSITIVE_KEYWORDS):
        return "positive"
    return "neutral"


def _parse_notice_date(raw: Any) -> str | None:
    text = str(raw or "").strip()
    if len(text) < 10:
        return None
    try:
        return dt.date.fromisoformat(text[:10]).isoformat()
    except ValueError:
        return None


def _is_a_share_code(code: str) -> bool:
    return len(code) == 6 and code.isdigit() and code[0] in "0134689"


def fetch_announcement_page(
    *, page_index: int, page_size: int, symbol: str | None = None, timeout: int = 15,
) -> dict[str, Any]:
    """Fetch a page of public A-share announcement metadata via the allowlisted host."""
    params: dict[str, Any] = {
        "sr": -1, "page_size": page_size, "page_index": page_index,
        "ann_type": "A", "client_source": "web", "f_node": 0, "s_node": 0,
    }
    if symbol:
        params["stock_list"] = symbol
    url = f"{ANNOUNCE_URL}?{urllib.parse.urlencode(params)}"
    return external_get_json_multi([url], ALLOWED_HOSTS, timeout=timeout)


def aggregate_announcements(
    items: list[dict[str, Any]],
    *, market: str, since_date: str, until_date: str, symbol_filter: set[str] | None = None,
) -> list[tuple[str, str, str, int, int, int, int, str]]:
    """Aggregate raw Eastmoney announcement records into ``symbol_event_daily`` upsert rows."""
    buckets: dict[tuple[str, str], dict[str, Any]] = {}
    seen_keys: set[tuple[str, str, str]] = set()
    for item in items:
        notice_date = _parse_notice_date(item.get("notice_date") or item.get("display_time"))
        if not notice_date or notice_date < since_date or notice_date > until_date:
            continue
        title = str(item.get("title_ch") or item.get("title") or "").strip()
        if not title:
            continue
        truncated = title[:MAX_TITLE_LEN]
        category = classify_title(title)
        for entry in item.get("codes") or []:
            code = str((entry or {}).get("stock_code") or "").strip()
            if not _is_a_share_code(code) or (symbol_filter is not None and code not in symbol_filter):
                continue
            dedup_key = (code, notice_date, truncated)
            if dedup_key in seen_keys:
                continue
            seen_keys.add(dedup_key)
            bucket = buckets.setdefault(
                (code, notice_date), {"positive": 0, "negative": 0, "neutral": 0, "highlights": []},
            )
            bucket[category] += 1
            if len(bucket["highlights"]) < MAX_HIGHLIGHTS_PER_DAY:
                bucket["highlights"].append({"date": notice_date, "title": truncated, "category": category})
    rows: list[tuple[str, str, str, int, int, int, int, str]] = []
    for (symbol, trade_date), b in sorted(buckets.items()):
        pos, neg, neu = b["positive"], b["negative"], b["neutral"]
        rows.append((market, symbol, trade_date, pos + neg + neu, pos, neg, neu,
                     json.dumps(b["highlights"], ensure_ascii=False)))
    return rows


def collect_items(
    *, since_date: str, symbols: list[str], page_size: int, max_pages: int, gap: float,
) -> list[dict[str, Any]]:
    """Collect announcement items within ``[since_date, today]`` across requested pages."""
    collected: list[dict[str, Any]] = []
    targets: list[str | None] = symbols if symbols else [None]
    for ti, sym in enumerate(targets):
        for page in range(1, max(max_pages, 1) + 1):
            data = (fetch_announcement_page(page_index=page, page_size=page_size, symbol=sym)).get("data") or {}
            batch = data.get("list") or []
            if not batch:
                break
            collected.extend(batch)
            valid_dates = [d for x in batch if (d := _parse_notice_date(x.get("notice_date") or x.get("display_time")))]
            if valid_dates and max(valid_dates) < since_date:
                break
            total = int(data.get("total_hits") or 0)
            if total and page * page_size >= total:
                break
            if page < max_pages and gap > 0:
                time.sleep(gap)
        if ti < len(targets) - 1 and gap > 0:
            time.sleep(gap)
    return collected


def build_parser() -> argparse.ArgumentParser:
    ap = argparse.ArgumentParser(description="Sync public A-share announcements to symbol_event_daily.")
    ap.add_argument("--market", default="A_SHARE")
    ap.add_argument("--days", type=int, default=7, help="Lookback calendar days (default: 7)")
    ap.add_argument("--symbols", default="", help="Comma-separated 6-digit codes (empty = market-wide)")
    ap.add_argument("--page-size", type=int, default=50)
    ap.add_argument("--max-pages", type=int, default=20)
    ap.add_argument("--gap", type=float, default=0.3)
    ap.add_argument("--dry-run", action="store_true", help="Fetch and print summary without DB writes")
    return ap


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    today = dt.datetime.now(SHANGHAI_TZ).date()
    since_date = (today - dt.timedelta(days=max(args.days, 1) - 1)).isoformat()
    until_date = today.isoformat()
    symbols = [s.strip() for s in args.symbols.split(",") if _is_a_share_code(s.strip())]
    items = collect_items(
        since_date=since_date, symbols=symbols, page_size=max(1, min(args.page_size, 100)),
        max_pages=max(1, args.max_pages), gap=max(0.0, args.gap),
    )
    rows = aggregate_announcements(
        items, market=args.market, since_date=since_date, until_date=until_date,
        symbol_filter=set(symbols) if symbols else None,
    )
    if not args.dry_run and rows:
        conn = pg_connect(require_password=True)
        try:
            with conn.cursor() as cur:
                cur.executemany(UPSERT_SQL, rows)
            conn.commit()
        finally:
            conn.close()
    summary: dict[str, Any] = {
        "event": "sync_announcements_summary", "market": args.market, "since_date": since_date,
        "until_date": until_date, "dry_run": bool(args.dry_run), "raw_items": len(items),
        "rows_upserted": 0 if args.dry_run else len(rows), "rows_prepared": len(rows),
    }
    if args.dry_run and rows:
        summary["samples"] = [
            {"symbol": r[1], "trade_date": r[2], "event_count": r[3], "positive_count": r[4],
             "negative_count": r[5], "neutral_count": r[6], "highlights": json.loads(r[7])[:3]}
            for r in rows[:5]
        ]
    print(json.dumps(summary, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
