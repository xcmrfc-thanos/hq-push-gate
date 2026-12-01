"""NL2Condition 用例（application 层）：LLM 解析 → 白名单校验 → 缓存 → CK 筛选。B16-A2 async 化。

B27 数据飞轮：检索 top-3 相似样本注入 prompt；解析成功回写正样本（ACTIVE）、UNKNOWN 回流待标注。
飞轮全链路 best-effort（repo 内部吞异常），不可用时行为与 B25 完全一致。
"""
from __future__ import annotations

import asyncio
import json

from ..domain.condition import (
    Condition, ConditionGroup, UnknownResult, cache_key, parse_condition, to_json,
)
from ..infrastructure.clickhouse import ClickHouseReader
from ..infrastructure.fewshot import FEW_SHOTS
from ..infrastructure.fewshot_repo import FewshotRepo
from ..infrastructure.llm_gateway import LLMGateway
from ..infrastructure.redis_cache import CondCache

SYSTEM_PROMPT = """你是股票行情筛选条件解析器。把用户的自然语言转换为以下 JSON 条件之一，只输出 JSON，不要输出任何解释或代码块：

股价大于/高于/超过 X 元 -> {"type":"PRICE_ABOVE","threshold":X}
股价小于/低于 X 元 -> {"type":"PRICE_BELOW","threshold":X}
股价在 X 到 Y 元之间 -> {"type":"PRICE_RANGE","low":X,"high":Y}
涨跌幅超过 X%（涨或跌都算）-> {"type":"PCT_CHANGE","threshold":X}
只要涨的 -> {"type":"PCT_CHANGE","threshold":X,"direction":"up"}
只要跌的 -> {"type":"PCT_CHANGE","threshold":X,"direction":"down"}
成交量大于 X 股（手=100股 需换算）-> {"type":"VOLUME_ABOVE","threshold":X}
成交量小于/低于 X 股 -> {"type":"VOLUME_BELOW","threshold":X}
涨跌幅在 X% 到 Y% 之间 -> {"type":"PCT_RANGE","low_pct":X,"high_pct":Y}
成交额大于 X 元（亿=1e8 需换算）-> {"type":"AMOUNT_ABOVE","threshold":X}

组合条件：多个条件同时满足 -> {"all":[条件1,条件2]}；任一满足 -> {"any":[条件1,条件2]}（嵌套最多2层，单组最多10个条件）。

无法对应以上任何条件时：
- 如果是股票相关的解释性问题（如"什么是MACD"、"涨停是什么意思"），输出 {"type":"UNKNOWN","mode":"explain","explain":"<简短中文解释，100字以内>"}
- 如果是完全无关的问题，输出 {"type":"UNKNOWN","mode":"off_topic"}
- 如果是需要指标/新闻/基本面的选股需求但当前不支持，输出 {"type":"UNKNOWN","mode":"unsupported","explain":"<说明支持哪些条件>"}

数值用阿拉伯数字，不带单位。只输出一个 JSON 对象。"""

# few-shot 示例（Branch 15 定义、B20 接线）：提升解析准确率，防提示词改动回归
SYSTEM_PROMPT = SYSTEM_PROMPT + "\n\n" + FEW_SHOTS


class UnknownCondition(ValueError):
    """LLM 无法解析为白名单条件。"""


class AIQueryService:
    def __init__(self, llm: LLMGateway, ck: ClickHouseReader, cache: CondCache,
                 fewshots: FewshotRepo | None = None) -> None:
        self.llm = llm
        self.ck = ck
        self.cache = cache
        self.fewshots = fewshots

    async def query(self, question: str, limit: int = 50, client_ip: str | None = None) -> dict:
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")

        key = cache_key(q)
        if (hit := await self.cache.get(key)) is not None:
            return {**hit, "cached": True}

        result = await self._parse(q, client_ip)

        # UnknownResult：不进 CK 查询，直接返回解释（HTTP 200，前端展示）
        if isinstance(result, UnknownResult):
            payload: dict = {
                "condition": {"type": "UNKNOWN", "mode": result.mode},
                "explain": result.explain,
                "symbols": [],
                "condition_version": 2,
            }
            await self.cache.put(key, payload)
            return {**payload, "cached": False}

        rows = await asyncio.to_thread(self.ck.screen, result, limit=limit)
        payload = {
            "condition": json.loads(to_json(result)),
            "symbols": rows,
            "condition_version": 2,  # ADR-042：schema 规范形版本（B26 前端订阅映射依据）
        }
        await self.cache.put(key, payload)
        return {**payload, "cached": False}

    async def _parse(self, question: str, client_ip: str | None = None) -> "Condition | ConditionGroup | UnknownResult":
        extra = ""
        if self.fewshots is not None:
            try:
                shots = await self.fewshots.top_k(question, k=3)
                if shots:
                    lines = "\n".join(
                        f'"{s["question"]}" -> {s["condition_json"]}' for s in shots)
                    extra = f"\n\n相似问法参考（仅示例，输出仍须符合白名单结构）：\n{lines}"
            except Exception:  # noqa: BLE001 检索失效 → 仅用内置 few-shot
                extra = ""
        text, _channel = await self.llm.complete(SYSTEM_PROMPT + extra, question, client_ip=client_ip)
        try:
            cond = parse_condition(text)
        except ValueError as exc:
            if self.fewshots is not None:
                try:
                    await self.fewshots.record_unknown(question)
                except Exception:  # noqa: BLE001
                    pass
            raise UnknownCondition(str(exc)) from exc
        if self.fewshots is not None and not isinstance(cond, UnknownResult):
            try:
                await self.fewshots.record_resolved(question, to_json(cond))
            except Exception:  # noqa: BLE001
                pass
        return cond
