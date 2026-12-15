#!/usr/bin/env python3
"""全市场 A 股元数据与选股静态/基本面宽表同步 → PostgreSQL symbol_meta（docs/14 P2-1 / ADR-043）。

数据源：东财 clist 免费接口（AKShare stock_zh_a_spot_em 同源）。
新增字段：is_st、market_board（MAIN/CHINEXT/STAR/BSE）、industry、market_cap、
float_cap、pe_ttm、pb、turnover_rate、volume_ratio。
SQL 全参数绑定（execute %s 占位符），幂等 ON CONFLICT DO UPDATE upsert。

用法：
  python3 scripts/backfill/sync_symbol_meta.py
环境：HQ_PG_HOST/PORT/USER/PASSWORD/DB（默认 127.0.0.1:23001 hqpush/hqpush/hqpush）
"""
import argparse
import os
import time
import urllib.parse

import psycopg

from netguard import external_get_json_multi

ALLOWED_HOSTS = {"push2.eastmoney.com", "push2delay.eastmoney.com"}
HOSTS = ["push2.eastmoney.com", "push2delay.eastmoney.com"]
# 沪主板+科创板 / 深主板+创业板 / 北交所
FS = "m:0+t:6,m:0+t:80,m:1+t:2,m:1+t:23,m:0+t:81+s:2048"
MIN_LIST_TS = 631152000  # 1990-01-01：过滤接口返回的占位小时间戳

UPSERT = """
INSERT INTO symbol_meta (
  market, symbol, name, board, list_date, status,
  is_st, market_board, industry, market_cap, float_cap,
  pe_ttm, pb, turnover_rate, volume_ratio,
  concepts, main_net_inflow, main_inflow_pct, roe
)
VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
ON CONFLICT (market, symbol) DO UPDATE SET
  name = EXCLUDED.name,
  board = EXCLUDED.board,
  list_date = EXCLUDED.list_date,
  status = EXCLUDED.status,
  is_st = EXCLUDED.is_st,
  market_board = EXCLUDED.market_board,
  industry = EXCLUDED.industry,
  market_cap = EXCLUDED.market_cap,
  float_cap = EXCLUDED.float_cap,
  pe_ttm = EXCLUDED.pe_ttm,
  pb = EXCLUDED.pb,
  turnover_rate = EXCLUDED.turnover_rate,
  volume_ratio = EXCLUDED.volume_ratio,
  concepts = EXCLUDED.concepts,
  main_net_inflow = EXCLUDED.main_net_inflow,
  main_inflow_pct = EXCLUDED.main_inflow_pct,
  roe = EXCLUDED.roe
"""


def derive_market_board(code: str) -> str:
    """按 A 股代码段推导上市板块。"""
    if code.startswith(("688", "689")):
        return "STAR"
    if code.startswith(("300", "301")):
        return "CHINEXT"
    if code.startswith(("43", "83", "87", "92")):
        return "BSE"
    return "MAIN"


def derive_is_st(name: str) -> int:
    upper = (name or "").upper()
    return 1 if ("ST" in upper or "退" in name) else 0


def _num_or_none(v) -> float | None:
    if isinstance(v, (int, float)):
        return float(v)
    return None


def fetch_page(page: int, size: int) -> dict:
    qs = urllib.parse.urlencode({
        "pn": page, "pz": size, "po": 1, "np": 1,
        "fltt": 2, "inav": 1, "fid": "f12", "fs": FS,
        # f8=换手率 f9=市盈率 f10=量比 f12=代码 f14=名称 f20=总市值 f21=流通市值 f23=市净率
        # f26=上市日 f37=ROE(%) f62=主力净流入(元) f100=行业 f103=概念板块 f184=主力净流入占比(%)
        "fields": "f8,f9,f10,f12,f13,f14,f20,f21,f23,f26,f37,f62,f100,f103,f184",
    })
    urls = [f"https://{h}/api/qt/clist/get?{qs}" for h in HOSTS]
    return external_get_json_multi(urls, ALLOWED_HOSTS)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--page-size", type=int, default=200)
    ap.add_argument("--gap", type=float, default=0.5)
    args = ap.parse_args()

    conn = psycopg.connect(
        host=os.environ.get("HQ_PG_HOST", "127.0.0.1"),
        port=int(os.environ.get("HQ_PG_PORT", "23001")),
        user=os.environ.get("HQ_PG_USER", "hqpush"),
        password=os.environ.get("HQ_PG_PASSWORD", "hqpush"),
        dbname=os.environ.get("HQ_PG_DB", "hqpush"),
    )
    total, page = 0, 1
    try:
        with conn.cursor() as cur:
            while True:
                data = fetch_page(page, args.page_size).get("data") or {}
                diff = data.get("diff") or []
                if not diff:
                    break
                for d in diff:
                    code = str(d.get("f12", ""))
                    if len(code) != 6:
                        continue
                    name = str(d.get("f14", ""))
                    industry = d.get("f100") or None
                    concepts_raw = d.get("f103")
                    concepts = str(concepts_raw).strip() if isinstance(concepts_raw, str) and concepts_raw.strip() else None
                    list_ts = d.get("f26")
                    list_date = (time.strftime("%Y-%m-%d", time.localtime(list_ts))
                                 if isinstance(list_ts, (int, float)) and list_ts > MIN_LIST_TS
                                 else None)
                    cur.execute(UPSERT, (
                        "A_SHARE", code, name, industry, list_date, 1,
                        derive_is_st(name), derive_market_board(code), industry,
                        _num_or_none(d.get("f20")), _num_or_none(d.get("f21")),
                        _num_or_none(d.get("f9")), _num_or_none(d.get("f23")),
                        _num_or_none(d.get("f8")), _num_or_none(d.get("f10")),
                        concepts, _num_or_none(d.get("f62")),
                        _num_or_none(d.get("f184")), _num_or_none(d.get("f37")),
                    ))
                conn.commit()
                total += len(diff)
                got = data.get("total") or 0
                if page * args.page_size >= got:
                    break
                page += 1
                time.sleep(args.gap)
        print(f"symbol_meta upserted: {total}")
    finally:
        conn.close()


if __name__ == "__main__":
    main()
