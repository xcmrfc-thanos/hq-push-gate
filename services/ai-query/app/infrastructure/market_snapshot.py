"""In-memory full-market snapshot store with atomic swap (lock-free reads) and 4D score fusion.

Zero new middleware: merges PostgreSQL ``symbol_meta LEFT JOIN symbol_score_latest``,
ClickHouse ``stock_daily_indicator``, and Redis ``snap:{market}:{symbol}`` into compact
frozen ``StockRow`` instances (~3 MB for ~5,000 A-share stocks).
"""
from __future__ import annotations

import asyncio
import datetime as _dt
import logging
import math
from contextlib import suppress
from dataclasses import dataclass
from typing import Any

log = logging.getLogger("ai-query.snapshot")

DEFAULT_HOT_INTERVAL_S = 2.0
DEFAULT_WARM_INTERVAL_S = 300.0
DEFAULT_REDIS_CHUNK_SIZE = 500


def _f(value: Any, default: float = 0.0) -> float:
    if value is None or value == "":
        return default
    try:
        num = float(value)
    except (TypeError, ValueError):
        return default
    return num if math.isfinite(num) else default


def _opt_f(value: Any) -> float | None:
    if value is None or value == "":
        return None
    try:
        num = float(value)
    except (TypeError, ValueError):
        return None
    return num if math.isfinite(num) else None


def _i(value: Any, default: int = 0) -> int:
    if value is None or value == "":
        return default
    try:
        return int(float(value))
    except (TypeError, ValueError):
        return default


@dataclass(frozen=True, slots=True)
class StockRow:
    """Immutable merged row combining real-time quote, fundamentals, indicators, and 4D scores."""

    market: str
    symbol: str
    name: str = ""
    board: str = ""
    market_board: str = ""
    industry: str = ""
    concepts: str = ""
    is_st: bool = False
    pe_ttm: float | None = None
    pb: float | None = None
    market_cap: float | None = None
    float_cap: float | None = None
    turnover_rate: float | None = None
    volume_ratio: float | None = None
    main_net_inflow: float | None = None
    main_inflow_pct: float | None = None
    roe: float | None = None
    # Real-time quote (Redis snap:{market}:{symbol})
    last: float = 0.0
    open: float = 0.0
    high: float = 0.0
    low: float = 0.0
    pre_close: float = 0.0
    pct: float = 0.0
    volume: float = 0.0
    amount: float = 0.0
    amplitude: float = 0.0
    ts: int = 0
    # Daily technical indicators (ClickHouse stock_daily_indicator)
    ind_close: float = 0.0
    ma5: float = 0.0
    ma10: float = 0.0
    ma20: float = 0.0
    ma60: float = 0.0
    ma_bull: int = 0
    macd_cross: int = 0
    rsi14: float = 0.0
    vol_ratio_5d: float = 0.0
    is_new_high_20d: int = 0
    is_new_high_60d: int = 0
    consec_up_days: int = 0
    consec_down_days: int = 0
    # 4D objective scores (PostgreSQL symbol_score_latest)
    score_total: float | None = None
    score_fundamental: float | None = None
    score_capital: float | None = None
    score_news: float | None = None
    score_behavior: float | None = None
    score_date: str | None = None

    def to_screen_dict(self, *, score_total_override: float | None = None) -> dict[str, Any]:
        """Serialize into the canonical ``AIScreenSymbol`` response dictionary."""
        eff_total = self.score_total if score_total_override is None else score_total_override
        return {
            "symbol": self.symbol,
            "name": self.name,
            "board": self.board,
            "market_board": self.market_board,
            "industry": self.industry,
            "concepts": self.concepts,
            "last": self.last,
            "pct": self.pct,
            "volume": self.volume,
            "amount": self.amount,
            "amplitude": self.amplitude,
            "pe_ttm": self.pe_ttm,
            "pb": self.pb,
            "market_cap": self.market_cap,
            "turnover_rate": self.turnover_rate,
            "volume_ratio": self.volume_ratio,
            "main_net_inflow": self.main_net_inflow,
            "main_inflow_pct": self.main_inflow_pct,
            "roe": self.roe,
            "rsi14": self.rsi14,
            "vol_ratio_5d": self.vol_ratio_5d,
            "consec_up_days": self.consec_up_days,
            "consec_down_days": self.consec_down_days,
            "ma5": self.ma5,
            "ma20": self.ma20,
            "ma60": self.ma60,
            "score_total": eff_total,
            "score_fundamental": self.score_fundamental,
            "score_capital": self.score_capital,
            "score_news": self.score_news,
            "score_behavior": self.score_behavior,
        }


def _parse_hot_hash(raw: dict[str, Any]) -> dict[str, Any]:
    last = _f(raw.get("last"))
    open_p = _f(raw.get("open"))
    high = _f(raw.get("high"))
    low = _f(raw.get("low"))
    pre_close = _f(raw.get("pre_close"))
    pct_raw = raw.get("pct")
    if pct_raw is not None and pct_raw != "":
        pct = round(_f(pct_raw), 2)
    elif pre_close > 0:
        pct = round((last - pre_close) / pre_close * 100.0, 2)
    else:
        pct = 0.0
    amp_raw = raw.get("amplitude")
    if amp_raw is not None and amp_raw != "":
        amplitude = round(_f(amp_raw), 2)
    elif pre_close > 0 and high >= low > 0:
        amplitude = round((high - low) / pre_close * 100.0, 2)
    else:
        amplitude = 0.0
    return {
        "last": last,
        "open": open_p,
        "high": high,
        "low": low,
        "pre_close": pre_close,
        "pct": pct,
        "volume": _f(raw.get("vol", raw.get("volume"))),
        "amount": _f(raw.get("amount")),
        "amplitude": amplitude,
        "ts": _i(raw.get("ts")),
    }


_WARM_PG_SQL = (
    "SELECT m.market, m.symbol, m.name, COALESCE(m.board, ''), COALESCE(m.market_board, ''), "
    "COALESCE(m.industry, COALESCE(m.board, '')), COALESCE(m.concepts, ''), m.is_st, "
    "m.pe_ttm, m.pb, m.market_cap, m.float_cap, m.turnover_rate, m.volume_ratio, "
    "m.main_net_inflow, m.main_inflow_pct, m.roe, "
    "sc.total_score, sc.fundamental_score, sc.capital_score, sc.news_score, sc.behavior_score, "
    "sc.score_date::text "
    "FROM symbol_meta m "
    "LEFT JOIN symbol_score_latest sc ON sc.market = m.market AND sc.symbol = m.symbol "
    "WHERE m.status = 1"
)


class MarketSnapshotStore:
    """Lock-free in-memory full-market store with warm (5m) and hot (2s) refresh cycles."""

    def __init__(
        self,
        pool: Any = None,
        ck: Any = None,
        rdb: Any = None,
        *,
        hot_interval_s: float = DEFAULT_HOT_INTERVAL_S,
        warm_interval_s: float = DEFAULT_WARM_INTERVAL_S,
        chunk_size: int = DEFAULT_REDIS_CHUNK_SIZE,
    ) -> None:
        self._pool = pool
        self._ck = ck
        self._rdb = rdb
        self._hot_interval_s = max(0.1, float(hot_interval_s))
        self._warm_interval_s = max(1.0, float(warm_interval_s))
        self._chunk_size = max(1, int(chunk_size))
        self._snapshot: dict[str, list[StockRow]] = {}
        self._by_symbol: dict[str, dict[str, StockRow]] = {}
        self._warm_meta: dict[str, dict[str, dict[str, Any]]] = {}
        self._warm_ind: dict[tuple[str, str], dict[str, Any]] = {}
        self._hot_quotes: dict[tuple[str, str], dict[str, Any]] = {}
        self._last_warm_at: str | None = None
        self._last_hot_at: str | None = None
        self._warm_task: asyncio.Task[None] | None = None
        self._hot_task: asyncio.Task[None] | None = None

    def get_market(self, market: str) -> list[StockRow]:
        """Lock-free read of the current immutable row list for ``market``."""
        return self._snapshot.get(market, [])

    def get_row(self, market: str, symbol: str) -> StockRow | None:
        """Lock-free O(1) lookup for a single symbol row."""
        return self._by_symbol.get(market, {}).get(symbol)

    def has_market(self, market: str) -> bool:
        """Return True when ``market`` has at least one loaded row."""
        return bool(self._snapshot.get(market))

    def stats(self) -> dict[str, Any]:
        """Return counts per market and last refresh timestamps."""
        snap = self._snapshot
        return {
            "markets": {m: len(rows) for m, rows in snap.items()},
            "total_symbols": sum(len(rows) for rows in snap.values()),
            "last_warm_at": self._last_warm_at,
            "last_hot_at": self._last_hot_at,
        }

    def replace_market(self, market: str, rows: list[StockRow]) -> None:
        """Atomically swap the immutable row list for ``market`` (useful for tests/bootstrap)."""
        frozen_list = list(rows)
        new_snap = dict(self._snapshot)
        new_snap[market] = frozen_list
        new_idx = dict(self._by_symbol)
        new_idx[market] = {r.symbol: r for r in frozen_list}
        self._snapshot = new_snap
        self._by_symbol = new_idx

    def _rebuild_and_swap(self) -> dict[str, int]:
        new_snap: dict[str, list[StockRow]] = {}
        new_idx: dict[str, dict[str, StockRow]] = {}
        for market, sym_map in self._warm_meta.items():
            rows: list[StockRow] = []
            idx: dict[str, StockRow] = {}
            for sym, meta in sym_map.items():
                ind = self._warm_ind.get((market, sym))
                hot = self._hot_quotes.get((market, sym))
                row = StockRow(
                    market=market,
                    symbol=sym,
                    name=meta["name"],
                    board=meta["board"],
                    market_board=meta["market_board"],
                    industry=meta["industry"],
                    concepts=meta["concepts"],
                    is_st=meta["is_st"],
                    pe_ttm=meta["pe_ttm"],
                    pb=meta["pb"],
                    market_cap=meta["market_cap"],
                    float_cap=meta["float_cap"],
                    turnover_rate=meta["turnover_rate"],
                    volume_ratio=meta["volume_ratio"],
                    main_net_inflow=meta["main_net_inflow"],
                    main_inflow_pct=meta["main_inflow_pct"],
                    roe=meta["roe"],
                    last=hot["last"] if hot else 0.0,
                    open=hot["open"] if hot else 0.0,
                    high=hot["high"] if hot else 0.0,
                    low=hot["low"] if hot else 0.0,
                    pre_close=hot["pre_close"] if hot else 0.0,
                    pct=hot["pct"] if hot else 0.0,
                    volume=hot["volume"] if hot else 0.0,
                    amount=hot["amount"] if hot else 0.0,
                    amplitude=hot["amplitude"] if hot else 0.0,
                    ts=hot["ts"] if hot else 0,
                    ind_close=ind["ind_close"] if ind else 0.0,
                    ma5=ind["ma5"] if ind else 0.0,
                    ma10=ind["ma10"] if ind else 0.0,
                    ma20=ind["ma20"] if ind else 0.0,
                    ma60=ind["ma60"] if ind else 0.0,
                    ma_bull=ind["ma_bull"] if ind else 0,
                    macd_cross=ind["macd_cross"] if ind else 0,
                    rsi14=ind["rsi14"] if ind else 0.0,
                    vol_ratio_5d=ind["vol_ratio_5d"] if ind else 0.0,
                    is_new_high_20d=ind["is_new_high_20d"] if ind else 0,
                    is_new_high_60d=ind["is_new_high_60d"] if ind else 0,
                    consec_up_days=ind["consec_up_days"] if ind else 0,
                    consec_down_days=ind["consec_down_days"] if ind else 0,
                    score_total=meta["score_total"],
                    score_fundamental=meta["score_fundamental"],
                    score_capital=meta["score_capital"],
                    score_news=meta["score_news"],
                    score_behavior=meta["score_behavior"],
                    score_date=meta["score_date"],
                )
                rows.append(row)
                idx[sym] = row
            new_snap[market] = rows
            new_idx[market] = idx
        # Atomic reference swap for lock-free readers.
        self._snapshot = new_snap
        self._by_symbol = new_idx
        return {m: len(r) for m, r in new_snap.items()}

    async def refresh_warm(self) -> dict[str, int]:
        """Run 1 batch PG query + 1 batch CK query and atomically swap immutable rows."""
        meta_by_market: dict[str, dict[str, dict[str, Any]]] = {}
        if self._pool is not None:
            try:
                async with self._pool.connection() as conn, conn.cursor() as cur:
                    await cur.execute(_WARM_PG_SQL)
                    pg_rows = await cur.fetchall()
                for r in pg_rows:
                    mkt = str(r[0] or "")
                    sym = str(r[1] or "")
                    if not mkt or not sym:
                        continue
                    meta_by_market.setdefault(mkt, {})[sym] = {
                        "name": str(r[2] or ""),
                        "board": str(r[3] or ""),
                        "market_board": str(r[4] or ""),
                        "industry": str(r[5] or ""),
                        "concepts": str(r[6] or ""),
                        "is_st": bool(r[7]),
                        "pe_ttm": _opt_f(r[8]),
                        "pb": _opt_f(r[9]),
                        "market_cap": _opt_f(r[10]),
                        "float_cap": _opt_f(r[11]),
                        "turnover_rate": _opt_f(r[12]),
                        "volume_ratio": _opt_f(r[13]),
                        "main_net_inflow": _opt_f(r[14]),
                        "main_inflow_pct": _opt_f(r[15]),
                        "roe": _opt_f(r[16]),
                        "score_total": _opt_f(r[17]) if len(r) > 17 else None,
                        "score_fundamental": _opt_f(r[18]) if len(r) > 18 else None,
                        "score_capital": _opt_f(r[19]) if len(r) > 19 else None,
                        "score_news": _opt_f(r[20]) if len(r) > 20 else None,
                        "score_behavior": _opt_f(r[21]) if len(r) > 21 else None,
                        "score_date": str(r[22]) if len(r) > 22 and r[22] is not None else None,
                    }
            except Exception as exc:  # noqa: BLE001 keep previous snapshot on transient DB error
                log.warning("warm refresh PG query failed: %s", exc)
                return {m: len(r) for m, r in self._snapshot.items()}

        if not meta_by_market:
            return {m: len(r) for m, r in self._snapshot.items()}

        ind_map = self._warm_ind
        if self._ck is not None and hasattr(self._ck, "fetch_latest_indicators"):
            try:
                ind_map = await self._ck.fetch_latest_indicators()
            except Exception as exc:  # noqa: BLE001 retain previous indicators if CK fails
                log.warning("warm refresh CK query failed: %s", exc)

        self._warm_meta = meta_by_market
        self._warm_ind = ind_map
        counts = self._rebuild_and_swap()
        self._last_warm_at = _dt.datetime.now(_dt.UTC).isoformat()
        return counts

    async def refresh_hot(self) -> int:
        """Pipeline ``HGETALL snap:{market}:{symbol}`` in 500-symbol chunks and swap atomically."""
        if self._rdb is None or not self._warm_meta:
            return 0
        updated = 0
        new_hot = dict(self._hot_quotes)
        try:
            for market, sym_map in self._warm_meta.items():
                symbols = list(sym_map.keys())
                for start in range(0, len(symbols), self._chunk_size):
                    chunk = symbols[start : start + self._chunk_size]
                    pipe = self._rdb.pipeline(transaction=False)
                    for sym in chunk:
                        pipe.hgetall(f"snap:{market}:{sym}")
                    results = await pipe.execute()
                    for sym, raw in zip(chunk, results, strict=False):
                        if isinstance(raw, dict) and raw:
                            new_hot[(market, sym)] = _parse_hot_hash(raw)
                            updated += 1
        except Exception as exc:  # noqa: BLE001 retain previous snapshot on Redis error
            log.warning("hot refresh Redis pipeline failed: %s", exc)
            return 0

        self._hot_quotes = new_hot
        self._rebuild_and_swap()
        self._last_hot_at = _dt.datetime.now(_dt.UTC).isoformat()
        return updated

    def start(self) -> None:
        """Launch background warm and hot refresh tasks."""
        if self._warm_task is None or self._warm_task.done():
            self._warm_task = asyncio.create_task(self._warm_loop())
        if self._hot_task is None or self._hot_task.done():
            self._hot_task = asyncio.create_task(self._hot_loop())

    async def _warm_loop(self) -> None:
        while True:
            await self.refresh_warm()
            if self._rdb is not None:
                await self.refresh_hot()
            await asyncio.sleep(self._warm_interval_s)

    async def _hot_loop(self) -> None:
        while True:
            await asyncio.sleep(self._hot_interval_s)
            await self.refresh_hot()

    async def aclose(self) -> None:
        """Cancel and await background refresh tasks cleanly."""
        for task in (self._warm_task, self._hot_task):
            if task is not None:
                task.cancel()
                with suppress(asyncio.CancelledError):
                    await task
        self._warm_task = None
        self._hot_task = None
