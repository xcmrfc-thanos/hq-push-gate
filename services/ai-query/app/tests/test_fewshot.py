"""Unit tests for few-shot retrieval, pending flywheel inserts, and rowcount checks."""
from __future__ import annotations

from uuid import uuid4

import pytest

from app.application.nl2cond import AIQueryService, UnknownCondition
from app.infrastructure.fewshot_repo import FewshotRepo, select_top
from app.tests.conftest import FakeCache, FakeCK, FakeLLM, RecordingPool, run


def test_select_top_ranks_and_handles_empty():
    samples = [
        {"id": 1, "question": "股价大于10元", "condition_json": '{"type":"PRICE_ABOVE","threshold":10}'},
        {"id": 3, "question": "涨幅超过5%的股票", "condition_json": '{"type":"PCT_CHANGE","threshold":5}'},
    ]
    assert select_top("涨幅超过8%的股票", samples, k=2)[0]["id"] == 3
    assert select_top("完全不同", samples, k=3) == []
    assert select_top("", samples, k=3) == []


class FakeFewshots:
    def __init__(self, shots=None) -> None:
        self.shots = shots or []
        self.resolved: list[tuple[str, str]] = []
        self.unknown: list[str] = []

    async def top_k(self, question: str, k: int = 3):
        return self.shots

    async def record_resolved(self, question: str, condition_json: str) -> None:
        self.resolved.append((question, condition_json))

    async def record_unknown(self, question: str) -> None:
        self.unknown.append(question)


def test_service_records_resolved_unknown_and_injects_shots():
    fs = FakeFewshots(
        [{"id": 1, "question": "涨幅超过5%的股票", "condition_json": '{"type":"PCT_CHANGE","threshold":5}'}]
    )
    llm = FakeLLM('{"type":"PRICE_ABOVE","threshold":100}')
    svc = AIQueryService(llm, FakeCK(), FakeCache(), fewshots=fs, enable_fast_parser=False)
    run(svc.query("价格超过100元的股票"))
    assert len(fs.resolved) == 1
    assert "相似问法参考" in llm.systems[0]

    bad_fs = FakeFewshots()
    bad_svc = AIQueryService(FakeLLM("not valid json"), FakeCK(), FakeCache(), fewshots=bad_fs)
    with pytest.raises(UnknownCondition):
        run(bad_svc.query("无效"))
    assert bad_fs.unknown == ["无效"]


def test_service_unknown_result_does_not_write_resolved():
    fs = FakeFewshots()
    svc = AIQueryService(
        FakeLLM('{"type":"UNKNOWN","mode":"unsupported","explain":"不支持"}'),
        FakeCK(),
        FakeCache(),
        fewshots=fs,
    )
    out = run(svc.query("优质白马股"))
    assert out["condition"]["mode"] == "unsupported" and fs.resolved == []


def test_repo_inserts_pending_on_conflict_and_async_queue():
    pool = RecordingPool()
    repo = FewshotRepo(pool)
    run(repo.record_resolved("涨幅超过5%", '{"type":"PCT_CHANGE","threshold":5}'))
    insert = [e for e in pool.executed if e[0].startswith("INSERT INTO fewshot_sample")]
    assert len(insert) == 1 and insert[0][1][3] == "PENDING"
    assert "ON CONFLICT (question) DO UPDATE" in insert[0][0]
    assert "fewshot_sample.hit_count + 1" in insert[0][0]

    # Verify bounded async background queue offloads writes off critical path.
    async def queue_case() -> None:
        q_pool = RecordingPool()
        q_repo = FewshotRepo(q_pool, max_queue_size=4)
        assert q_repo.enqueue_resolved("测试问法", '{"type":"MA_BULL"}') is True
        assert q_repo.enqueue_unknown("未知问法") is True
        await q_repo.flush()
        await q_repo.aclose()
        assert len(q_pool.executed) == 2
        assert all("ON CONFLICT (question) DO UPDATE" in sql for sql, _ in q_pool.executed)

    run(queue_case())

    zero_pool = RecordingPool(rowcount=0)
    zero_repo = FewshotRepo(zero_pool)
    assert run(zero_repo.set_status(uuid4(), "ACTIVE")) is False
    assert run(zero_repo.set_condition(uuid4(), "{}")) is False

    degraded = FewshotRepo(pool=None)
    assert run(degraded.list_active()) == []
    assert run(degraded.stats()) == {}
