"""PostgreSQL repository and bigram-Jaccard retriever for ``fewshot_sample``.

All operations are best-effort so flywheel failures never disrupt the NL-to-condition path.
"""
from __future__ import annotations

import asyncio
import time
from contextlib import suppress
from typing import Any
from uuid import UUID

from psycopg.rows import dict_row
from psycopg_pool import AsyncConnectionPool

LIST_TTL_SECONDS = 30.0
_VALID_STATUS = ("ACTIVE", "PENDING", "REJECTED")
_DEFAULT_QUEUE_SIZE = 256


def _bigrams(text: str) -> frozenset[str]:
    t = "".join(ch for ch in text.lower() if ch.isalnum())
    if not t:
        return frozenset()
    grams = frozenset(t[i : i + 2] for i in range(len(t) - 1))
    return grams or frozenset({t})


def _select_top_precomputed(
    question: str,
    samples: list[dict[str, Any]],
    sample_grams: list[frozenset[str]],
    k: int = 3,
) -> list[dict[str, Any]]:
    qg = _bigrams(question)
    if not qg:
        return []
    scored: list[tuple[float, dict[str, Any]]] = []
    for s, sg in zip(samples, sample_grams, strict=False):
        union = len(qg | sg)
        if not union:
            continue
        score = len(qg & sg) / union
        if score > 0:
            scored.append((score, s))
    scored.sort(key=lambda p: -p[0])
    return [s for _, s in scored[:k]]


def select_top(question: str, samples: list[dict[str, Any]], k: int = 3) -> list[dict[str, Any]]:
    """关键词重合度检索 top-k（字符二元组 Jaccard；零分不入选）。"""
    grams = [_bigrams(str(s.get("question", ""))) for s in samples]
    return _select_top_precomputed(question, samples, grams, k)


class FewshotRepo:
    """fewshot_sample 访问 + 进程内 30s 预计算二元组缓存 + 异步有界回流队列。"""

    def __init__(
        self,
        pool: AsyncConnectionPool | None = None,
        ttl: float = LIST_TTL_SECONDS,
        max_queue_size: int = _DEFAULT_QUEUE_SIZE,
    ) -> None:
        self._pool = pool
        self._ttl = ttl
        self._cache: tuple[float, list[dict[str, Any]], list[frozenset[str]]] | None = None
        self._lock = asyncio.Lock()
        self._max_queue_size = max(1, int(max_queue_size))
        self._queue: asyncio.Queue[tuple[str, str | None, str, str]] | None = None
        self._worker: asyncio.Task[None] | None = None

    def invalidate(self) -> None:
        self._cache = None

    def start(self) -> None:
        """Start the background flywheel writer worker if an event loop is running."""
        if self._pool is None:
            return
        if self._worker is not None and not self._worker.done():
            return
        try:
            loop = asyncio.get_running_loop()
        except RuntimeError:
            return
        if self._queue is None:
            self._queue = asyncio.Queue(maxsize=self._max_queue_size)
        self._worker = loop.create_task(self._drain_loop())

    async def _drain_loop(self) -> None:
        assert self._queue is not None
        while True:
            question, condition_json, source, status_new = await self._queue.get()
            try:
                await self._upsert(question, condition_json, source, status_new)
            finally:
                self._queue.task_done()

    def _enqueue(self, question: str, condition_json: str | None, source: str, status_new: str) -> bool:
        if self._pool is None:
            return False
        self.start()
        if self._queue is None:
            return False
        try:
            self._queue.put_nowait((question, condition_json, source, status_new))
            return True
        except asyncio.QueueFull:
            return False

    def enqueue_resolved(self, question: str, condition_json: str) -> bool:
        """Non-blocking offload of a resolved sample onto the bounded async queue."""
        return self._enqueue(question, condition_json, "online_hit", "PENDING")

    def enqueue_unknown(self, question: str) -> bool:
        """Non-blocking offload of an unknown sample onto the bounded async queue."""
        return self._enqueue(question, None, "online_unknown", "PENDING")

    async def flush(self) -> None:
        """Wait until all currently queued flywheel writes have completed."""
        if self._queue is not None:
            await self._queue.join()

    async def aclose(self) -> None:
        """Cancel and join the background flywheel worker cleanly."""
        if self._worker is None:
            return
        self._worker.cancel()
        with suppress(asyncio.CancelledError):
            await self._worker
        self._worker = None

    async def _fetch_active(self) -> list[dict[str, Any]]:
        if self._pool is None:
            return []
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor(row_factory=dict_row) as cur:
                    await cur.execute(
                        "SELECT id::text, question, condition_json::text AS condition_json, hit_count "
                        "FROM fewshot_sample "
                        "WHERE status = 'ACTIVE' AND condition_json IS NOT NULL "
                        "ORDER BY hit_count DESC, id LIMIT 500"
                    )
                    return [dict(r) for r in await cur.fetchall()]
        except Exception:  # noqa: BLE001 表未建/DB 不可达 → 空语料降级
            return []

    async def _get_cached_active(self) -> tuple[list[dict[str, Any]], list[frozenset[str]]]:
        cached = self._cache
        if cached is not None and time.monotonic() - cached[0] < self._ttl:
            return cached[1], cached[2]
        # Perform PG I/O outside self._lock so concurrent callers never block on a single lock.
        rows = await self._fetch_active()
        grams = [_bigrams(str(r.get("question", ""))) for r in rows]
        async with self._lock:
            self._cache = (time.monotonic(), rows, grams)
            return rows, grams

    async def list_active(self) -> list[dict[str, Any]]:
        rows, _grams = await self._get_cached_active()
        return rows

    async def top_k(self, question: str, k: int = 3) -> list[dict[str, Any]]:
        rows, grams = await self._get_cached_active()
        return _select_top_precomputed(question, rows, grams, k)

    async def record_resolved(self, question: str, condition_json: str) -> None:
        """解析成功（护栏已验证）：去重 +1；新样本以 PENDING 入库，管理员审核置 ACTIVE 后才进 prompt。"""
        await self._upsert(question, condition_json, "online_hit", "PENDING")

    async def record_unknown(self, question: str) -> None:
        """UNKNOWN 拒答回流：新样本 PENDING 待人工标注（condition 为空）。"""
        await self._upsert(question, None, "online_unknown", "PENDING")

    async def _upsert(
        self,
        question: str,
        condition_json: str | None,
        source: str,
        status_new: str,
    ) -> None:
        if self._pool is None:
            return
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor() as cur:
                    await cur.execute(
                        "INSERT INTO fewshot_sample (question, condition_json, source, status, hit_count) "
                        "VALUES (%s, %s::jsonb, %s, %s, 1) "
                        "ON CONFLICT (question) DO UPDATE "
                        "SET hit_count = fewshot_sample.hit_count + 1",
                        (question, condition_json, source, status_new),
                    )
        except Exception:  # noqa: BLE001 best-effort，飞轮写入失败不影响主流程
            return

    async def set_status(self, sample_id: UUID, status: str) -> bool:
        if self._pool is None or status not in _VALID_STATUS:
            return False
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor() as cur:
                    await cur.execute(
                        "UPDATE fewshot_sample SET status = %s WHERE id = %s::uuid",
                        (status, sample_id),
                    )
                    updated = bool(cur.rowcount)
                    if updated:
                        self.invalidate()
                    return updated
        except Exception:  # noqa: BLE001
            return False

    async def set_condition(self, sample_id: UUID, condition_json: str) -> bool:
        if self._pool is None:
            return False
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor() as cur:
                    await cur.execute(
                        "UPDATE fewshot_sample SET condition_json = %s::jsonb, status = 'PENDING' WHERE id = %s::uuid",
                        (condition_json, sample_id),
                    )
                    updated = bool(cur.rowcount)
                    if updated:
                        self.invalidate()
                    return updated
        except Exception:  # noqa: BLE001
            return False

    async def list_page(self, status: str | None = None, limit: int = 100) -> list[dict[str, Any]]:
        if self._pool is None:
            return []
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor(row_factory=dict_row) as cur:
                    if status:
                        await cur.execute(
                            "SELECT id::text, question, condition_json::text AS condition_json, source, status, "
                            "hit_count, created_at "
                            "FROM fewshot_sample WHERE status = %s ORDER BY id DESC LIMIT %s",
                            (status, int(limit)),
                        )
                    else:
                        await cur.execute(
                            "SELECT id::text, question, condition_json::text AS condition_json, source, status, "
                            "hit_count, created_at "
                            "FROM fewshot_sample ORDER BY id DESC LIMIT %s",
                            (int(limit),),
                        )
                    return [dict(r) for r in await cur.fetchall()]
        except Exception:  # noqa: BLE001
            return []

    async def stats(self) -> dict[str, int]:
        if self._pool is None:
            return {}
        try:
            async with self._pool.connection() as conn:
                async with conn.cursor() as cur:
                    await cur.execute(
                        "SELECT status, source, COUNT(*) FROM fewshot_sample "
                        "GROUP BY status, source"
                    )
                    rows = await cur.fetchall()
            return {f"{status}:{source}": int(n) for status, source, n in rows}
        except Exception:  # noqa: BLE001
            return {}
