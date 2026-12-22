"""NL2Condition 用例（application 层）：LLM 解析 → 白名单校验 → 条件解析缓存 → CK 实时筛选。B16-A2 async 化。

B27 数据飞轮：检索 top-3 相似样本注入 prompt；解析成功回写待审核样本（PENDING）、UNKNOWN 回流待标注。
飞轮全链路 best-effort（repo 内部吞异常），不可用时行为与 B25 完全一致。
缓存仅存 NL -> 规范化条件 / UnknownResult，行情结果永远实时查询。
"""
from __future__ import annotations

import asyncio
import json

from ..domain.condition import (
    Condition, ConditionGroup, ScreenFilters, UnknownResult, _extract_json, cache_key,
    parse_condition, parse_filters, to_json,
)
from ..application.summary import build_screen_summary
from ..infrastructure.clickhouse import ClickHouseReader, MARKET_WHITELIST, SORT_WHITELIST
from ..infrastructure.fewshot import FEW_SHOTS
from ..infrastructure.fewshot_repo import FewshotRepo
from ..infrastructure.llm_gateway import LLMGateway
from ..infrastructure.redis_cache import CondCache
from ..infrastructure.symbol_repo import SymbolMetaRepo

SYSTEM_PROMPT = """你是股票行情筛选条件解析器。把用户的自然语言转换为以下 JSON 条件之一，只输出 JSON，不要输出任何解释或代码块：

实时行情条件：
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

日频技术指标/形态条件：
均线多头排列 -> {"type":"MA_BULL"}
MACD金叉 -> {"type":"MACD_GOLDEN"}
RSI低于/超卖 X（0<X<100）-> {"type":"RSI_BELOW","threshold":X}
RSI高于/超买 X（0<X<100）-> {"type":"RSI_ABOVE","threshold":X}
创20日或60日新高 -> {"type":"NEW_HIGH","period":20} 或 {"type":"NEW_HIGH","period":60}
连涨/连续上涨 N 天（2<=N<=20）-> {"type":"CONSEC_UP","days":N}

组合条件：多个条件同时满足 -> {"all":[条件1,条件2]}；任一满足 -> {"any":[条件1,条件2]}（嵌套最多2层，单组最多10个条件）。

无法对应以上任何条件时：
- 如果是股票相关的解释性问题（如"什么是MACD"、"涨停是什么意思"），输出 {"type":"UNKNOWN","mode":"explain","explain":"<简短中文解释，100字以内>"}
- 如果是完全无关的问题，输出 {"type":"UNKNOWN","mode":"off_topic"}
- 如果是需要预测未来涨跌/新闻舆情等不支持的需求，输出 {"type":"UNKNOWN","mode":"unsupported","explain":"<说明当前支持的条件>"}

数值用阿拉伯数字，不带单位。只输出一个 JSON 对象。"""

CHAT_SYSTEM_PROMPT = """你是多轮对话式股票筛选器 DSL 编译器。结合上一轮筛选状态与用户当前话术，输出一个 JSON 对象（不要输出任何代码块或额外文字）：
{
  "condition": <保留或更新后的条件 JSON（遵循白名单：PRICE_ABOVE/BELOW/RANGE、PCT_CHANGE/RANGE、VOLUME_ABOVE/BELOW、AMOUNT_ABOVE、MA_BULL、MACD_GOLDEN、RSI_BELOW/ABOVE、NEW_HIGH、CONSEC_UP 或 all/any 组合）>,
  "filters": {
    "exclude_st": true/false（可选，排除ST/*ST）,
    "boards": ["MAIN","CHINEXT","STAR","BSE"]（可选，主板/创业板/科创板/北交所）,
    "industries": ["半导体", ...]（可选，行业关键词）,
    "concepts": ["人工智能", "算力", ...]（可选，概念题材关键词）,
    "pe_min": 数值, "pe_max": 数值, "pb_max": 数值,
    "market_cap_min": 数值(元，亿=1e8), "market_cap_max": 数值(元),
    "turnover_min": 数值(%), "vol_ratio_min": 数值,
    "main_inflow_min": 数值(主力净流入元，万=1e4，亿=1e8),
    "main_inflow_pct_min": 数值(主力净流入占比%), "roe_min": 数值(ROE%)
  },
  "sort_by": "pct_desc"|"pct_asc"|"amount_desc"|"volume_desc"|"last_desc"|"last_asc",
  "changes": "<一句话说明本轮相对上一轮做了什么调整>"
}
规则：
1. 若用户只说过滤/排序追问（如"去掉ST"、"只要主板"、"按成交额排"），保留上一轮 condition，只修改 filters 或 sort_by；
2. 若上一轮无 condition 且用户只给了过滤项（如"半导体主板股票"），给一个温和默认 condition {"type":"PRICE_ABOVE","threshold":0.01} 并填好 filters；
3. 若用户问概念问题（如"什么是量比"）或无关/预测未来问题，直接输出 {"type":"UNKNOWN","mode":"explain|off_topic|unsupported","explain":"..."}。
数值用阿拉伯数字，不带单位。只输出一个 JSON 对象。"""

# few-shot 示例（Branch 15 定义、B20 接线）：提升解析准确率，防提示词改动回归
SYSTEM_PROMPT = SYSTEM_PROMPT + "\n\n" + FEW_SHOTS


class UnknownCondition(ValueError):
    """LLM 无法解析为白名单条件。"""


class AIQueryService:
    def __init__(self, llm: LLMGateway, ck: ClickHouseReader, cache: CondCache,
                 fewshots: FewshotRepo | None = None,
                 symbol_meta: SymbolMetaRepo | None = None) -> None:
        self.llm = llm
        self.ck = ck
        self.cache = cache
        self.fewshots = fewshots
        self.symbol_meta = symbol_meta

    async def parse_only(self, question: str, client_ip: str | None = None) -> dict:
        """仅执行自然语言 → 条件解析（不查 CK；消除前端 AI 生成后双次查库）。"""
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")
        result, cached = await self._parse_cached(q, client_ip)
        if isinstance(result, UnknownResult):
            return {
                "condition": {"type": "UNKNOWN", "mode": result.mode},
                "explain": result.explain,
                "condition_version": 2,
                "cached": cached,
            }
        return {
            "condition": json.loads(to_json(result)),
            "condition_version": 2,
            "cached": cached,
        }

    async def screen(self, cond: "Condition | ConditionGroup", market: str = "A_SHARE",
                     limit: int = 50, sort_by: str = "pct_desc",
                     filters: ScreenFilters | None = None) -> dict:
        """执行条件筛选（含排序白名单 + 静态/基本面过滤 + symbol_meta 补全 + 客观盘面总结）。"""
        rows = await self._screen_rows(cond, market=market, limit=limit, sort_by=sort_by, filters=filters)
        payload: dict = {
            "condition": json.loads(to_json(cond)),
            "symbols": rows,
            "sort_by": sort_by,
            "market": market,
            "summary": build_screen_summary(rows, filters),
            "condition_version": 2,
        }
        if filters and not filters.is_empty():
            payload["filters"] = filters.model_dump(exclude_none=True)
        return payload

    async def chat(self, question: str, prev_condition: dict | None = None,
                   prev_filters: dict | None = None, prev_sort_by: str = "pct_desc",
                   market: str = "A_SHARE", limit: int = 50,
                   client_ip: str | None = None) -> dict:
        """多轮对话式选股（docs/14 P2-2）：结合上一轮条件/过滤/排序增量编译 DSL 并产出客观摘要。"""
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        base_sort = prev_sort_by if prev_sort_by in SORT_WHITELIST else "pct_desc"

        # 上一轮状态不可信：强制过白名单规范化，仅序列化安全对象，杜绝 prompt 注入/超大 JSON
        safe_prev_condition: dict | None = None
        if prev_condition is not None:
            parsed_prev = parse_condition(prev_condition)
            if not isinstance(parsed_prev, UnknownResult):
                safe_prev_condition = json.loads(to_json(parsed_prev))
        safe_prev_filters: dict = {}
        if prev_filters is not None:
            parsed_prev_filters = parse_filters(prev_filters)
            if parsed_prev_filters is not None:
                safe_prev_filters = parsed_prev_filters.model_dump(exclude_none=True)

        ctx_state = {
            "prev_condition": safe_prev_condition,
            "prev_filters": safe_prev_filters,
            "prev_sort_by": base_sort,
        }
        user_msg = f"上一轮状态：{json.dumps(ctx_state, ensure_ascii=False)}\n用户当前输入：{q}"
        text, _channel = await self.llm.complete(CHAT_SYSTEM_PROMPT, user_msg, max_tokens=800, client_ip=client_ip)
        try:
            obj = _extract_json(text)
        except ValueError as exc:
            raise UnknownCondition(str(exc)) from exc

        if obj.get("type") == "UNKNOWN":
            unk = parse_condition(obj)
            assert isinstance(unk, UnknownResult)
            return {
                "condition": {"type": "UNKNOWN", "mode": unk.mode},
                "explain": unk.explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "condition_version": 2,
            }

        raw_cond = obj.get("condition") if "condition" in obj else obj
        if raw_cond is None and safe_prev_condition is not None:
            raw_cond = safe_prev_condition
        try:
            cond = parse_condition(raw_cond)
        except ValueError as exc:
            raise UnknownCondition(str(exc)) from exc
        if isinstance(cond, UnknownResult):
            return {
                "condition": {"type": "UNKNOWN", "mode": cond.mode},
                "explain": cond.explain,
                "filters": safe_prev_filters,
                "sort_by": base_sort,
                "symbols": [],
                "condition_version": 2,
            }

        raw_filters = obj.get("filters") if "filters" in obj else safe_prev_filters
        try:
            filters = parse_filters(raw_filters)
        except ValueError as exc:
            raise UnknownCondition(f"invalid filters: {exc}") from exc

        sort_by = obj.get("sort_by") if obj.get("sort_by") in SORT_WHITELIST else base_sort
        changes = str(obj.get("changes") or "").strip()[:200]
        rows = await self._screen_rows(cond, market=market, limit=limit, sort_by=sort_by, filters=filters)
        return {
            "condition": json.loads(to_json(cond)),
            "filters": filters.model_dump(exclude_none=True) if filters else {},
            "sort_by": sort_by,
            "market": market,
            "changes": changes,
            "symbols": rows,
            "summary": build_screen_summary(rows, filters),
            "condition_version": 2,
        }

    async def query(self, question: str, limit: int = 50, client_ip: str | None = None,
                    market: str = "A_SHARE", sort_by: str = "pct_desc") -> dict:
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        if sort_by not in SORT_WHITELIST:
            raise ValueError(f"unsupported sort_by: {sort_by}")

        result, cached = await self._parse_cached(q, client_ip)

        # UnknownResult：不进 CK 查询，直接返回解释（HTTP 200，前端展示）
        if isinstance(result, UnknownResult):
            payload: dict = {
                "condition": {"type": "UNKNOWN", "mode": result.mode},
                "explain": result.explain,
                "symbols": [],
                "condition_version": 2,
            }
            return {**payload, "cached": cached}

        # 条件解析可缓存，行情结果永远实时执行（limit/sort_by/market 永远生效）
        rows = await self._screen_rows(result, market=market, limit=limit, sort_by=sort_by)
        payload = {
            "condition": json.loads(to_json(result)),
            "symbols": rows,
            "sort_by": sort_by,
            "market": market,
            "condition_version": 2,  # ADR-042：schema 规范形版本（B26 前端订阅映射依据）
        }
        return {**payload, "cached": cached}

    async def _parse_cached(self, q: str, client_ip: str | None = None
                            ) -> tuple["Condition | ConditionGroup | UnknownResult", bool]:
        """NL -> 解析结果缓存（仅缓存条件对象/UnknownResult，不含行情快照）。

        命中缓存跳过 LLM 调用返回 cached=True；UnknownResult 直接复用，有效条件仍实时查 CK。
        """
        key = cache_key(q)
        hit = await self.cache.get(key)
        if hit is not None and isinstance(hit.get("condition"), dict):
            raw = hit["condition"]
            if raw.get("type") == "UNKNOWN":
                mode = raw.get("mode", "unsupported")
                if mode not in ("explain", "off_topic", "unsupported"):
                    mode = "unsupported"
                return UnknownResult(mode=mode, explain=hit.get("explain")), True
            try:
                cond = parse_condition(raw)
            except ValueError:
                cond = None
            if cond is not None and not isinstance(cond, UnknownResult):
                return cond, True

        result = await self._parse(q, client_ip)
        if isinstance(result, UnknownResult):
            await self.cache.put(key, {
                "condition": {"type": "UNKNOWN", "mode": result.mode},
                "explain": result.explain,
            })
        else:
            await self.cache.put(key, {"condition": json.loads(to_json(result))})
        return result, False

    async def _screen_rows(self, cond: "Condition | ConditionGroup", market: str,
                           limit: int, sort_by: str,
                           filters: ScreenFilters | None = None) -> list[dict]:
        allowed_symbols: list[str] | None = None
        if self.symbol_meta is not None and filters is not None and not filters.is_empty():
            allowed_symbols = await self.symbol_meta.filter_symbols(market, filters)
            if allowed_symbols is not None and len(allowed_symbols) == 0:
                return []

        if allowed_symbols is not None:
            rows = await asyncio.to_thread(
                self.ck.screen, cond, market=market, limit=limit, sort_by=sort_by,
                allowed_symbols=allowed_symbols,
            )
        else:
            rows = await asyncio.to_thread(self.ck.screen, cond, market=market, limit=limit, sort_by=sort_by)

        if self.symbol_meta is not None and rows:
            meta_map = await self.symbol_meta.lookup(market, [str(r.get("symbol", "")) for r in rows])
            enriched: list[dict] = []
            for r in rows:
                info = meta_map.get(str(r.get("symbol", "")))
                if info:
                    enriched.append({
                        **r,
                        "name": info.get("name", ""),
                        "board": info.get("board", ""),
                        "market_board": info.get("market_board", ""),
                        "industry": info.get("industry", info.get("board", "")),
                        "concepts": info.get("concepts", ""),
                        "pe_ttm": info.get("pe_ttm"),
                        "market_cap": info.get("market_cap"),
                        "turnover_rate": info.get("turnover_rate"),
                        "main_net_inflow": info.get("main_net_inflow"),
                        "main_inflow_pct": info.get("main_inflow_pct"),
                        "roe": info.get("roe"),
                    })
                else:
                    enriched.append(dict(r))
            return enriched
        return rows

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
