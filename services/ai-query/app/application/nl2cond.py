"""NL2Condition 用例（application 层）：LLM 解析 → 白名单校验 → 条件解析缓存 → CK 实时筛选。B16-A2 async 化。

B27 数据飞轮：检索 top-3 相似样本注入 prompt；解析成功回写待审核样本（PENDING）、UNKNOWN 回流待标注。
飞轮全链路 best-effort（repo 内部吞异常），不可用时行为与 B25 完全一致。
缓存仅存 NL -> 规范化条件 / UnknownResult，行情结果永远实时查询。
"""
from __future__ import annotations

import asyncio
import json
import math
import re

from ..domain.condition import (
    Condition, ConditionGroup, ScreenFilters, UnknownResult, _extract_json, cache_key,
    parse_condition, parse_filters, to_json,
)
from ..application.summary import DISCLAIMER, build_screen_summary
from ..infrastructure.clickhouse import ClickHouseReader, MARKET_WHITELIST, SORT_WHITELIST
from ..infrastructure.fewshot import FEW_SHOTS
from ..infrastructure.fewshot_repo import FewshotRepo
from ..infrastructure.llm_gateway import LLMGateway
from ..infrastructure.redis_cache import CondCache
from ..infrastructure.symbol_repo import SymbolMetaRepo, sort_rows_by_fundamental

# 基本面排序由 symbol_meta 补全后在应用层执行（ClickHouse 侧使用安全默认排序取数）
FUNDAMENTAL_SORT_OPTIONS = frozenset({
    "pe_asc", "pe_desc", "market_cap_desc", "market_cap_asc",
    "turnover_desc", "main_inflow_desc", "roe_desc",
})
EXTENDED_SORT_WHITELIST = frozenset(SORT_WHITELIST) | FUNDAMENTAL_SORT_OPTIONS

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
振幅大于/超过 X% -> {"type":"AMPLITUDE_ABOVE","threshold":X}
涨停（默认阈值 9.8%，20cm 板块可显式给 threshold）-> {"type":"LIMIT_UP"} 或 {"type":"LIMIT_UP","threshold":19.8}

日频技术指标/形态条件：
均线多头排列 -> {"type":"MA_BULL"}
MACD金叉 -> {"type":"MACD_GOLDEN"}
MACD死叉 -> {"type":"MACD_DEATH"}
RSI低于/超卖 X（0<X<100）-> {"type":"RSI_BELOW","threshold":X}
RSI高于/超买 X（0<X<100）-> {"type":"RSI_ABOVE","threshold":X}
创20日或60日新高 -> {"type":"NEW_HIGH","period":20} 或 {"type":"NEW_HIGH","period":60}
连涨/连续上涨 N 天（2<=N<=20）-> {"type":"CONSEC_UP","days":N}
连跌/连续下跌 N 天（2<=N<=20）-> {"type":"CONSEC_DOWN","days":N}
站上/突破 N 日均线（N∈5/10/20/60）-> {"type":"ABOVE_MA","period":N}
放量/量比大于 X 倍（5日量比）-> {"type":"VOL_RATIO_ABOVE","threshold":X}

组合条件：多个条件同时满足 -> {"all":[条件1,条件2]}；任一满足 -> {"any":[条件1,条件2]}（嵌套最多2层，单组最多10个条件）。

排序选项（多轮对话/筛选参数，不从自然语言解析进 condition）：pct_desc（涨幅降序）、pct_asc（涨幅升序）、amount_desc（成交额降序）、volume_desc（成交量降序）、last_desc（股价降序）、last_asc（股价升序）、pe_asc（市盈率升序）、pe_desc（市盈率降序）、market_cap_desc（市值降序）、market_cap_asc（市值升序）、turnover_desc（换手率降序）、main_inflow_desc（主力净流入降序）、roe_desc（ROE降序）、vol_ratio_desc（量比降序）、rsi_asc（RSI升序）、amplitude_desc（振幅降序）。

无法对应以上任何条件时：
- 如果是股票相关的解释性问题（如"什么是MACD"、"涨停是什么意思"），输出 {"type":"UNKNOWN","mode":"explain","explain":"<简短中文解释，100字以内>"}
- 如果是完全无关的问题，输出 {"type":"UNKNOWN","mode":"off_topic"}
- 如果是需要预测未来涨跌/新闻舆情等不支持的需求，输出 {"type":"UNKNOWN","mode":"unsupported","explain":"<说明当前支持的条件>"}

数值用阿拉伯数字，不带单位。只输出一个 JSON 对象。"""

CHAT_SYSTEM_PROMPT = """你是多轮对话式股票筛选器 DSL 编译器。结合上一轮筛选状态、上一轮摘要与用户当前话术，输出一个 JSON 对象（不要输出任何代码块或额外文字）：
{
  "condition": <保留或更新后的条件 JSON（遵循 20 类白名单：PRICE_ABOVE/PRICE_BELOW/PRICE_RANGE、PCT_CHANGE/PCT_RANGE、VOLUME_ABOVE/VOLUME_BELOW、AMOUNT_ABOVE、AMPLITUDE_ABOVE、LIMIT_UP、MA_BULL、MACD_GOLDEN、MACD_DEATH、RSI_BELOW/RSI_ABOVE、NEW_HIGH、CONSEC_UP、CONSEC_DOWN、ABOVE_MA、VOL_RATIO_ABOVE 或 all/any 组合）>,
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
  "sort_by": "pct_desc"|"pct_asc"|"amount_desc"|"volume_desc"|"last_desc"|"last_asc"|"pe_asc"|"pe_desc"|"market_cap_desc"|"market_cap_asc"|"turnover_desc"|"main_inflow_desc"|"roe_desc"|"vol_ratio_desc"|"rsi_asc"|"amplitude_desc",
  "changes": "<一句话说明本轮相对上一轮做了什么调整>"
}
规则：
1. 若用户只说过滤/排序追问（如"去掉ST"、"只要主板"、"按成交额排"），保留上一轮 condition，只修改 filters 或 sort_by；
2. 若上一轮无 condition 且用户只给了过滤项（如"半导体主板股票"），给一个温和默认 condition {"type":"PRICE_ABOVE","threshold":0.01} 并填好 filters；
3. 若用户问概念问题（如"什么是量比"）或无关/预测未来问题，直接输出 {"type":"UNKNOWN","mode":"explain|off_topic|unsupported","explain":"..."}；
4. 当上下文中提供了上一轮摘要 prev_summary，且用户追问"刚才这批票里哪个行业最多/对比前两只"等结果统计对比时，输出 {"type":"UNKNOWN","mode":"explain","explain":"<仅基于上一轮真实筛选摘要的客观数据汇总/对比，附免责声明：以上统计仅基于当前筛选结果客观汇总，不构成任何投资建议。严禁买卖点推荐、目标价或任何投资建议>"}，不要输出 unsupported。
数值用阿拉伯数字，不带单位。只输出一个 JSON 对象。"""

# few-shot 示例（Branch 15 定义、B20 接线）：提升解析准确率，防提示词改动回归
SYSTEM_PROMPT = SYSTEM_PROMPT + "\n\n" + FEW_SHOTS

# prev_summary 白名单字段与安全下限（防 prompt 注入/超大上下文；仅保留客观摘要字段）
_PREV_SUMMARY_FIELDS = frozenset({"total", "avg_pct", "top_industries", "symbols"})
_PREV_SUMMARY_SYMBOL_FIELDS = ("symbol", "name", "industry", "board", "pct", "last", "amount")
_ADVICE_RE = re.compile(
    r"买入|卖出|推荐|建议[买卖]|加仓|减仓|建仓|清仓|目标价|止盈|止损|抄底|逃顶|"
    r"必涨|必跌|稳赚|重仓|满仓|割肉|看多|看空|翻倍|牛股"
)
_FOLLOWUP_STATS_RE = re.compile(
    r"刚才|这批|上面|上一轮|其中|里面|行业|最多|对比|比较|前两|前2|前二|前几|前三|前五|"
    r"平均|多少|哪只|哪个|第一|涨跌|分布|汇总|统计|最高|最低"
)
_PREDICTION_RE = re.compile(
    r"预测|明天|后天|未来|走势|前景|会涨|会跌|能涨|能跌|该买|能不能买|可以买|买点|卖点|推荐买|建议买"
)


def _safe_text(value: object, max_len: int = 40) -> str | None:
    if not isinstance(value, str):
        return None
    cleaned = "".join(ch for ch in value if ch >= " " and ch != "\x7f").strip()
    if not cleaned:
        return None
    return cleaned[:max_len]


def _safe_number(value: object) -> float | None:
    if value is None or isinstance(value, bool):
        return None
    try:
        num = float(value)
    except (TypeError, ValueError):
        return None
    if not math.isfinite(num):
        return None
    return num


def sanitize_prev_summary(raw: object) -> dict | None:
    """仅保留白名单精简摘要：命中总数/平均涨跌幅/Top3 行业/前 5 只标的快照。

    兼容旧版 PC 端传入字符串：尝试 JSON 解析；非 JSON 字符串安全忽略（不报错）。
    """
    if isinstance(raw, str):
        try:
            raw = json.loads(raw)
        except (TypeError, ValueError):
            return None
    if not isinstance(raw, dict):
        return None
    out: dict = {}
    total = _safe_number(raw.get("total"))
    if total is not None and total >= 0:
        out["total"] = int(total)
    avg_pct = _safe_number(raw.get("avg_pct"))
    if avg_pct is not None:
        out["avg_pct"] = round(avg_pct, 2)

    industries = raw.get("top_industries")
    if isinstance(industries, list):
        cleaned_ind: list[dict] = []
        for item in industries[:3]:
            if isinstance(item, str):
                name = _safe_text(item, 32)
                if name:
                    cleaned_ind.append({"name": name, "count": 0})
                continue
            if not isinstance(item, dict):
                continue
            name = _safe_text(item.get("name"), 32)
            count = _safe_number(item.get("count"))
            if name and count is not None and count >= 0:
                cleaned_ind.append({"name": name, "count": int(count)})
        if cleaned_ind:
            out["top_industries"] = cleaned_ind[:3]

    raw_symbols = raw.get("symbols")
    if raw_symbols is None:
        raw_symbols = raw.get("top_symbols")
    if isinstance(raw_symbols, list):
        cleaned_rows: list[dict] = []
        for row in raw_symbols[:5]:
            if not isinstance(row, dict):
                continue
            snap: dict = {}
            for field in _PREV_SUMMARY_SYMBOL_FIELDS:
                if field not in row:
                    continue
                if field in ("pct", "last", "amount"):
                    num = _safe_number(row.get(field))
                    if num is not None:
                        snap[field] = round(num, 2) if field != "amount" else round(num, 2)
                else:
                    txt = _safe_text(row.get(field), 32)
                    if txt:
                        snap[field] = txt
            if snap:
                cleaned_rows.append(snap)
        if cleaned_rows:
            out["symbols"] = cleaned_rows[:5]
    return out or None


def _attach_disclaimer(text: str) -> str:
    base = (text or "").strip()
    if "不构成任何投资建议" in base:
        return base[:500]
    disclaimer = DISCLAIMER
    budget = 500 - len(disclaimer) - 1
    if len(base) > budget:
        base = base[: max(0, budget - 1)] + "…" if budget > 0 else ""
    return (base + " " + disclaimer).strip()[:500]


def _build_prev_summary_explain(summary: dict, question: str = "") -> str:
    """基于上一轮真实筛选摘要生成确定性客观说明（零 LLM 幻觉、无投资建议）。"""
    parts: list[str] = []
    total = summary.get("total")
    avg_pct = summary.get("avg_pct")
    if total is not None:
        tail = f"，平均涨跌幅 {avg_pct:+.2f}%" if isinstance(avg_pct, (int, float)) else ""
        parts.append(f"上一轮共命中 {total} 只标的{tail}。")
    elif isinstance(avg_pct, (int, float)):
        parts.append(f"上一轮标的平均涨跌幅 {avg_pct:+.2f}%。")

    inds = summary.get("top_industries") or []
    if inds:
        top = inds[0]
        desc = "、".join(f"{x['name']}({x['count']}只)" for x in inds[:3])
        parts.append(f"行业分布最多的是 {top['name']}（{top['count']}只），Top3 行业为：{desc}。")

    syms = summary.get("symbols") or []
    def _fmt_sym(row: dict) -> str:
        label = row.get("name") or row.get("symbol") or "未知标的"
        if row.get("name") and row.get("symbol"):
            label = f"{row['name']}({row['symbol']})"
        bits = []
        if isinstance(row.get("pct"), (int, float)):
            bits.append(f"涨跌幅 {row['pct']:+.2f}%")
        if isinstance(row.get("last"), (int, float)):
            bits.append(f"最新价 {row['last']:.2f}")
        if isinstance(row.get("amount"), (int, float)):
            bits.append(f"成交额 {row['amount']:.0f}元")
        if row.get("industry"):
            bits.append(f"行业 {row['industry']}")
        return label + ("（" + "，".join(bits) + "）" if bits else "")

    if syms:
        if len(syms) >= 2:
            parts.append("前两只标的对比：" + _fmt_sym(syms[0]) + "；" + _fmt_sym(syms[1]) + "。")
        parts.append("前 5 只标的快照：" + "；".join(_fmt_sym(x) for x in syms[:5]) + "。")
    if not parts:
        parts.append("上一轮摘要未包含可统计的标的明细。")
    explicit = "以上仅基于上一轮筛选结果客观汇总，不构成任何投资建议。"
    body = "".join(parts)
    budget = 500 - len(explicit) - 1
    if len(body) > budget:
        body = body[: max(0, budget - 1)] + "…" if budget > 0 else ""
    return (body + " " + explicit).strip()[:500]


def _is_followup_stats_question(question: str) -> bool:
    return bool(_FOLLOWUP_STATS_RE.search(question)) and not bool(_PREDICTION_RE.search(question))


def _finalize_unknown(mode: str, explain: str | None, question: str,
                      safe_prev_summary: dict | None) -> tuple[str, str | None]:
    if safe_prev_summary is None:
        return mode, explain
    if mode == "unsupported" and _is_followup_stats_question(question):
        return "explain", _build_prev_summary_explain(safe_prev_summary, question)
    if mode == "explain":
        text = explain or ""
        if not text.strip() or _ADVICE_RE.search(text):
            return "explain", _build_prev_summary_explain(safe_prev_summary, question)
        return "explain", _attach_disclaimer(text)
    return mode, explain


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

    async def preview_frequency(self, cond: "Condition | ConditionGroup", market: str = "A_SHARE",
                                days: int = 30, filters: ScreenFilters | None = None) -> dict:
        """近 days 个交易日命中频次预览（ClickHouseReader.preview_frequency；过滤条件走 symbol_meta 下推）。"""
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        allowed_symbols: list[str] | None = None
        if self.symbol_meta is not None and filters is not None and not filters.is_empty():
            allowed_symbols = await self.symbol_meta.filter_symbols(market, filters)
        return await asyncio.to_thread(
            self.ck.preview_frequency, cond, market=market, days=days,
            allowed_symbols=allowed_symbols,
        )

    async def chat(self, question: str, prev_condition: dict | None = None,
                   prev_filters: dict | None = None, prev_sort_by: str = "pct_desc",
                   market: str = "A_SHARE", limit: int = 50,
                   client_ip: str | None = None,
                   prev_summary: dict | str | None = None) -> dict:
        """多轮对话式选股（docs/14 P2-2）：结合上一轮条件/过滤/排序/摘要增量编译 DSL 并产出客观摘要。"""
        q = question.strip()
        if not q or len(q) > 500:
            raise ValueError("question required (1..500 chars)")
        if market not in MARKET_WHITELIST:
            raise ValueError(f"unsupported market: {market}")
        base_sort = prev_sort_by if prev_sort_by in EXTENDED_SORT_WHITELIST else "pct_desc"
        safe_prev_summary = sanitize_prev_summary(prev_summary)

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
            "prev_summary": safe_prev_summary,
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
            mode, explain = _finalize_unknown(unk.mode, unk.explain, q, safe_prev_summary)
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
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
            mode, explain = _finalize_unknown(cond.mode, cond.explain, q, safe_prev_summary)
            return {
                "condition": {"type": "UNKNOWN", "mode": mode},
                "explain": explain,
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

        sort_by = obj.get("sort_by") if obj.get("sort_by") in EXTENDED_SORT_WHITELIST else base_sort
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
        if sort_by not in EXTENDED_SORT_WHITELIST:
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

        fundamental_sort = sort_by in FUNDAMENTAL_SORT_OPTIONS
        # 基本面排序在应用层基于 symbol_meta 补全字段执行；CK 侧仅用白名单安全排序取候选
        query_sort = sort_by if sort_by in SORT_WHITELIST else "pct_desc"
        query_limit = max(limit, 200) if fundamental_sort else limit

        if allowed_symbols is not None:
            rows = await asyncio.to_thread(
                self.ck.screen, cond, market=market, limit=query_limit, sort_by=query_sort,
                allowed_symbols=allowed_symbols,
            )
        else:
            rows = await asyncio.to_thread(
                self.ck.screen, cond, market=market, limit=query_limit, sort_by=query_sort,
            )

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
                        "pb": info.get("pb"),
                        "market_cap": info.get("market_cap"),
                        "turnover_rate": info.get("turnover_rate"),
                        "volume_ratio": info.get("volume_ratio"),
                        "main_net_inflow": info.get("main_net_inflow"),
                        "main_inflow_pct": info.get("main_inflow_pct"),
                        "roe": info.get("roe"),
                    })
                else:
                    enriched.append(dict(r))
            rows = enriched
        if fundamental_sort:
            rows = sort_rows_by_fundamental(rows, sort_by)[:limit]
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
