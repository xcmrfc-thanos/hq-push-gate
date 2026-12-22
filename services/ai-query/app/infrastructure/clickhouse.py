"""ClickHouse 适配器：最新快照筛选（U0 直读 CK；Doris 启用后此模块替换为 Doris 查询，docs/09 §5.1）。

安全口径：
- 条件类型来自 domain 白名单枚举 → 分支内固定 SQL 片段（非用户文本拼接）；
- 数值一律 {name:Type} 参数占位下发（与 /quote/kline、脚本族同口径）；组合树下参数名唯一化；
- 默认读宽表 stock_snapshot_latest（HQ_AI_SCREEN_SNAPSHOT_TABLE 可回滚 tick_local 白名单）。
- 排序/命中原因（Branch 15）：结果按 last_price 降序，附命中原因（命中的条件片段描述）。
- v2（ADR-042）：PctChange 按 direction 分支（up: pct>=t / down: pct<=-t / both: |pct|>=t），
  边界语义与 Flink matchPctChange 对齐；ConditionGroup(all/any) 生成嵌套括号片段。
"""
from __future__ import annotations

import os
import time
from itertools import count

import httpx

from ..domain.condition import (
    AmountAbove, ConditionGroup, ConditionNode, ConsecUp, MaBull, MacdGolden, NewHigh,
    PctChange, PctRange, PriceAbove, PriceBelow, PriceRange, RsiAbove, RsiBelow,
    VolumeAbove, VolumeBelow, has_indicator_condition,
)

# 排序白名单（固定 SQL 片段，防止排序字段注入；默认按涨跌幅降序贴合 A 股选股习惯）
SORT_WHITELIST: dict[str, str] = {
    "pct_desc": "pct DESC, last_price DESC",
    "pct_asc": "pct ASC, last_price DESC",
    "amount_desc": "amount DESC, last_price DESC",
    "volume_desc": "volume DESC, last_price DESC",
    "last_desc": "last_price DESC",
    "last_asc": "last_price ASC",
}

MARKET_WHITELIST = frozenset({"A_SHARE", "HK", "US", "CRYPTO"})
SNAPSHOT_TABLE_WHITELIST = frozenset({"stock_snapshot_latest", "tick_local"})
DEFAULT_SNAPSHOT_TABLE = "stock_snapshot_latest"
DEFAULT_LOOKBACK_DAYS = 7
INDICATOR_LOOKBACK_DAYS = 30


def _cond_fragment(cond: ConditionNode, params: dict[str, str], seq: count) -> str:
    """条件 → 固定 HAVING 片段；数值经参数占位绑定（组合树参数名经 seq 唯一化）。"""
    if isinstance(cond, ConditionGroup):
        children = cond.all if cond.all is not None else cond.any
        joiner = " AND " if cond.all is not None else " OR "
        return "(" + joiner.join(
            _cond_fragment(child, params, seq) for child in (children or [])) + ")"
    if isinstance(cond, PriceAbove):
        return _bind(params, seq, "last_price > {p:Float64}", cond.threshold)
    if isinstance(cond, PriceBelow):
        return _bind(params, seq, "last_price < {p:Float64}", cond.threshold)
    if isinstance(cond, PriceRange):
        name = f"p{next(seq)}"
        params[name + "lo"] = repr(cond.low)
        params[name + "hi"] = repr(cond.high)
        return f"last_price >= {{{name}lo:Float64}} AND last_price <= {{{name}hi:Float64}}"
    if isinstance(cond, PctChange):
        pct = "(last_price - pre_close) / pre_close * 100.0"
        if cond.direction == "up":
            return _bind(params, seq, f"pre_close > 0 AND {pct} >= {{p:Float64}}", cond.threshold)
        if cond.direction == "down":
            return _bind(params, seq, f"pre_close > 0 AND {pct} <= -{{p:Float64}}", cond.threshold)
        return _bind(params, seq, f"pre_close > 0 AND abs({pct}) >= {{p:Float64}}", cond.threshold)
    if isinstance(cond, VolumeAbove):
        return _bind(params, seq, "volume > {p:Float64}", cond.threshold)
    if isinstance(cond, VolumeBelow):
        return _bind(params, seq, "volume < {p:Float64}", cond.threshold)
    if isinstance(cond, PctRange):
        pct = "(last_price - pre_close) / pre_close * 100.0"
        name = f"p{next(seq)}"
        params[name + "lo"] = repr(cond.low_pct)
        params[name + "hi"] = repr(cond.high_pct)
        return f"pre_close > 0 AND {pct} >= {{{name}lo:Float64}} AND {pct} <= {{{name}hi:Float64}}"
    if isinstance(cond, AmountAbove):
        return _bind(params, seq, "amount > {p:Float64}", cond.threshold)
    if isinstance(cond, MaBull):
        return "ind_ma_bull = 1"
    if isinstance(cond, MacdGolden):
        return "ind_macd_cross = 1"
    if isinstance(cond, RsiBelow):
        return _bind(params, seq, "ind_rsi14 > 0 AND ind_rsi14 <= {p:Float64}", cond.threshold)
    if isinstance(cond, RsiAbove):
        return _bind(params, seq, "ind_rsi14 >= {p:Float64}", cond.threshold)
    if isinstance(cond, NewHigh):
        return "ind_new_high_60d = 1" if cond.period == 60 else "ind_new_high_20d = 1"
    if isinstance(cond, ConsecUp):
        return _bind(params, seq, "ind_consec_up >= {p:UInt16}", cond.days)
    raise ValueError("unreachable")  # pragma: no cover


def _bind(params: dict[str, str], seq: count, template: str, value: float | int) -> str:
    """参数名取自 seq 保证组合树内唯一；值为数字字符串，只进参数位不进 SQL 文本。"""
    name = f"p{next(seq)}"
    params[name] = str(value) if isinstance(value, int) else repr(value)
    return template.replace("{p:", "{" + name + ":")


def _hit_reason(cond: ConditionNode, row: dict) -> str:
    """命中原因（可解释性，docs/10 §11 选股演进第 3 步）；组合树按连接词拼接子原因。"""
    if isinstance(cond, ConditionGroup):
        children = cond.all if cond.all is not None else cond.any
        joiner = " AND " if cond.all is not None else " OR "
        return joiner.join(_hit_reason(child, row) for child in (children or []))
    t = cond.type
    if t == "PRICE_ABOVE":
        return f"last {row['last']} > {cond.threshold}"
    if t == "PRICE_BELOW":
        return f"last {row['last']} < {cond.threshold}"
    if t == "PCT_CHANGE":
        if cond.direction in (None, "both"):
            return f"abs(pct) >= {cond.threshold}%"
        if cond.direction == "down":
            return f"pct <= -{cond.threshold}%"
        return f"pct >= {cond.threshold}%"
    if t == "VOLUME_ABOVE":
        return f"volume {row['volume']:.0f} > {cond.threshold:.0f}"
    if t == "VOLUME_BELOW":
        return f"volume {row['volume']:.0f} < {cond.threshold:.0f}"
    if t == "PCT_RANGE":
        return f"{cond.low_pct}% <= pct <= {cond.high_pct}%"
    if t == "AMOUNT_ABOVE":
        return f"amount {row.get('amount', 0):.0f} > {cond.threshold:.0f}"
    if t == "PRICE_RANGE":
        return f"{cond.low} <= {row['last']} <= {cond.high}"
    if t == "MA_BULL":
        return "均线多头排列"
    if t == "MACD_GOLDEN":
        return "MACD金叉"
    if t == "RSI_BELOW":
        return f"RSI14 <= {cond.threshold}"
    if t == "RSI_ABOVE":
        return f"RSI14 >= {cond.threshold}"
    if t == "NEW_HIGH":
        return f"创{cond.period}日新高"
    if t == "CONSEC_UP":
        return f"连涨 >= {cond.days} 天"
    return ""


class ClickHouseReader:
    def __init__(self, base_url: str | None = None, user: str | None = None,
                 password: str | None = None, timeout: float = 8.0,
                 lookback_days: int | None = None,
                 snapshot_table: str | None = None) -> None:
        self.base = (base_url or os.environ.get("HQ_CLICKHOUSE_URL", "http://127.0.0.1:23004")).rstrip("/")
        self.user = user if user is not None else os.environ.get("HQ_CLICKHOUSE_USER", "hqpush")
        self.password = password if password is not None else os.environ.get("HQ_CLICKHOUSE_PASSWORD", "hqpush")
        if lookback_days is None:
            raw = os.environ.get("HQ_AI_SCREEN_LOOKBACK_DAYS", str(DEFAULT_LOOKBACK_DAYS)).strip()
            lookback_days = int(raw) if raw.isdigit() else DEFAULT_LOOKBACK_DAYS
        self.lookback_days = max(0, lookback_days)
        table = snapshot_table if snapshot_table is not None else os.environ.get(
            "HQ_AI_SCREEN_SNAPSHOT_TABLE", DEFAULT_SNAPSHOT_TABLE)
        table = (table or "").strip()
        self.snapshot_table = table if table in SNAPSHOT_TABLE_WHITELIST else DEFAULT_SNAPSHOT_TABLE
        self._http = httpx.Client(timeout=timeout)

    def build_sql(self, cond: ConditionNode, market: str = "A_SHARE", limit: int = 50,
                  sort_by: str = "pct_desc", now_ms: int | None = None,
                  allowed_symbols: list[str] | None = None) -> tuple[str, dict[str, str]]:
        """生成参数化选股 SQL（固定白名单片段 + 参数占位，绝不拼接用户文本）。

        - 纯行情条件查配置的快照表（默认 stock_snapshot_latest，可回滚 tick_local），近 lookback_days 天分区裁剪；
        - 含日频技术指标条件时自动 LEFT JOIN 近 30 天 stock_daily_indicator（按 (date, ingest_version) 取 argMax）；
        - 若存在静态/基本面过滤器产出的候选集 allowed_symbols，则用参数数组下推裁剪。
        """
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        order_clause = SORT_WHITELIST.get(sort_by)
        if order_clause is None:
            raise ValueError(f"unsupported sort_by: {sort_by}")

        params: dict[str, str] = {"mkt": market, "lim": str(min(max(limit, 1), 200))}
        where_parts = ["market = {mkt:String}"]
        if self.lookback_days > 0:
            cur_ms = now_ms if now_ms is not None else int(time.time() * 1000)
            since_ms = cur_ms - self.lookback_days * 86_400_000
            params["since_ms"] = str(since_ms)
            where_parts.append("ts_ms >= {since_ms:Int64}")
        if allowed_symbols is not None:
            # ClickHouse HTTP Array(String) 参数格式：['600519','000001']，仅允许安全代码字符
            safe_syms = [s for s in allowed_symbols if s and s.replace(".", "").replace("-", "").isalnum()]
            params["syms"] = "[" + ",".join(f"'{s}'" for s in safe_syms) + "]"
            where_parts.append("symbol IN {syms:Array(String)}")

        having = _cond_fragment(cond, params, count())
        table = self.snapshot_table
        if not has_indicator_condition(cond):
            sql = f"""
SELECT symbol,
       argMax(last_price, (ts_ms, ingest_version)) AS last_price,
       argMax(pre_close, (ts_ms, ingest_version))  AS pre_close,
       if(argMax(pre_close, (ts_ms, ingest_version)) > 0,
          (argMax(last_price, (ts_ms, ingest_version)) - argMax(pre_close, (ts_ms, ingest_version)))
          / argMax(pre_close, (ts_ms, ingest_version)) * 100.0,
          0.0) AS pct,
       argMax(volume, (ts_ms, ingest_version))     AS volume,
       argMax(amount, (ts_ms, ingest_version))     AS amount
FROM {table}
WHERE {' AND '.join(where_parts)}
GROUP BY symbol
HAVING {having}
ORDER BY {order_clause}
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
            return sql, params

        params["ind_days"] = str(INDICATOR_LOOKBACK_DAYS)
        sql = f"""
SELECT s.symbol AS symbol,
       s.last_price AS last_price,
       s.pre_close AS pre_close,
       s.pct AS pct,
       s.volume AS volume,
       s.amount AS amount,
       coalesce(i.ind_ma_bull, 0) AS ind_ma_bull,
       coalesce(i.ind_macd_cross, 0) AS ind_macd_cross,
       coalesce(i.ind_rsi14, 0.0) AS ind_rsi14,
       coalesce(i.ind_new_high_20d, 0) AS ind_new_high_20d,
       coalesce(i.ind_new_high_60d, 0) AS ind_new_high_60d,
       coalesce(i.ind_consec_up, 0) AS ind_consec_up
FROM (
  SELECT symbol,
         argMax(last_price, (ts_ms, ingest_version)) AS last_price,
         argMax(pre_close, (ts_ms, ingest_version))  AS pre_close,
         if(argMax(pre_close, (ts_ms, ingest_version)) > 0,
            (argMax(last_price, (ts_ms, ingest_version)) - argMax(pre_close, (ts_ms, ingest_version)))
            / argMax(pre_close, (ts_ms, ingest_version)) * 100.0,
            0.0) AS pct,
         argMax(volume, (ts_ms, ingest_version))     AS volume,
         argMax(amount, (ts_ms, ingest_version))     AS amount
  FROM {table}
  WHERE {' AND '.join(where_parts)}
  GROUP BY symbol
) AS s
LEFT JOIN (
  SELECT symbol,
         argMax(ma_bull, (date, ingest_version)) AS ind_ma_bull,
         argMax(macd_cross, (date, ingest_version)) AS ind_macd_cross,
         argMax(rsi14, (date, ingest_version)) AS ind_rsi14,
         argMax(is_new_high_20d, (date, ingest_version)) AS ind_new_high_20d,
         argMax(is_new_high_60d, (date, ingest_version)) AS ind_new_high_60d,
         argMax(consec_up_days, (date, ingest_version)) AS ind_consec_up
  FROM stock_daily_indicator
  WHERE market = {{mkt:String}}
    AND date >= today() - {{ind_days:UInt16}}
  GROUP BY symbol
) AS i ON s.symbol = i.symbol
WHERE {having}
ORDER BY {order_clause}
LIMIT {{lim:UInt32}}
FORMAT JSON
"""
        return sql, params

    def screen(self, cond: ConditionNode, market: str = "A_SHARE", limit: int = 50,
               sort_by: str = "pct_desc", allowed_symbols: list[str] | None = None) -> list[dict]:
        if allowed_symbols is not None and len(allowed_symbols) == 0:
            return []
        sql, params = self.build_sql(
            cond, market=market, limit=limit, sort_by=sort_by, allowed_symbols=allowed_symbols,
        )
        # ClickHouse HTTP 入口不解析 x-www-form-urlencoded，只接受 multipart/form-data
        # （与官方 clickhouse-connect 一致：files 中的普通字段编码为 multipart 表单字段）；
        # query 与 param_* 全在 body 中传输，避免 6000 标的参数触发 414 URI Too Long。
        form = {"query": sql, **{f"param_{k}": v for k, v in params.items()}}
        resp = self._http.post(
            self.base + "/",
            files={k: (None, v) for k, v in form.items()},
            headers={"Authorization": _basic(self.user, self.password)},
        )
        if resp.status_code != 200:
            raise RuntimeError(f"clickhouse {resp.status_code}: {resp.text[:200]}")
        out: list[dict] = []
        for r in resp.json().get("data", []):
            last_price = float(r["last_price"])
            pre_close = float(r["pre_close"])
            pct = round((last_price - pre_close) / pre_close * 100, 2) if pre_close > 0 else 0.0
            row = {
                "symbol": r["symbol"],
                "last": last_price,
                "pct": pct,
                "volume": float(r["volume"]),
                "amount": float(r.get("amount", 0.0)),
            }
            row["hit_reason"] = _hit_reason(cond, row)
            out.append(row)
        return out

    def close(self) -> None:
        """释放底层 HTTP 连接池（lifespan 退出时调用）。"""
        try:
            self._http.close()
        except Exception:  # noqa: BLE001
            pass


def _basic(user: str, password: str) -> str:
    import base64
    token = base64.b64encode(f"{user}:{password}".encode()).decode()
    return f"Basic {token}"
