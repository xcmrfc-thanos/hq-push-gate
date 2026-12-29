"""Structured follow-up summary models and objective explanation helpers."""
from __future__ import annotations

import math
import re
from typing import Any

from pydantic import BaseModel, ConfigDict

from .summary import DISCLAIMER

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
_PREV_SUMMARY_SYMBOL_FIELDS = ("symbol", "name", "industry", "board", "pct", "last", "amount")


class AIChatIndustryStat(BaseModel):
    """Industry bucket entry inside ``AIChatPrevSummary``."""

    model_config = ConfigDict(extra="ignore")

    name: str
    count: int = 0


class AIChatSymbolSnapshot(BaseModel):
    """Compact symbol snapshot carried across chat turns."""

    model_config = ConfigDict(extra="ignore")

    symbol: str | None = None
    name: str | None = None
    industry: str | None = None
    board: str | None = None
    pct: float | None = None
    last: float | None = None
    amount: float | None = None


class AIChatPrevSummary(BaseModel):
    """Strict structured summary of the previous screening result."""

    model_config = ConfigDict(extra="ignore")

    total: int | None = None
    avg_pct: float | None = None
    top_industries: list[AIChatIndustryStat] | None = None
    symbols: list[AIChatSymbolSnapshot] | None = None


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


def sanitize_prev_summary(raw: AIChatPrevSummary | dict[str, Any] | None) -> dict[str, Any] | None:
    """Whitelist and clamp a structured previous-turn summary (rejects raw strings)."""
    if raw is None:
        return None
    if isinstance(raw, AIChatPrevSummary):
        data: dict[str, Any] = raw.model_dump(exclude_none=True)
    elif isinstance(raw, dict):
        data = raw
    else:
        return None

    out: dict[str, Any] = {}
    total = _safe_number(data.get("total"))
    if total is not None and total >= 0:
        out["total"] = int(total)
    avg_pct = _safe_number(data.get("avg_pct"))
    if avg_pct is not None:
        out["avg_pct"] = round(avg_pct, 2)

    industries = data.get("top_industries")
    if isinstance(industries, list):
        cleaned_ind: list[dict[str, Any]] = []
        for item in industries[:3]:
            if not isinstance(item, dict):
                continue
            name = _safe_text(item.get("name"), 32)
            count = _safe_number(item.get("count"))
            if name and count is not None and count >= 0:
                cleaned_ind.append({"name": name, "count": int(count)})
        if cleaned_ind:
            out["top_industries"] = cleaned_ind[:3]

    raw_symbols = data.get("symbols")
    if isinstance(raw_symbols, list):
        cleaned_rows: list[dict[str, Any]] = []
        for row in raw_symbols[:5]:
            if not isinstance(row, dict):
                continue
            snap: dict[str, Any] = {}
            for field in _PREV_SUMMARY_SYMBOL_FIELDS:
                if field not in row:
                    continue
                if field in ("pct", "last", "amount"):
                    num = _safe_number(row.get(field))
                    if num is not None:
                        snap[field] = round(num, 2)
                else:
                    txt = _safe_text(row.get(field), 32)
                    if txt:
                        snap[field] = txt
            if snap:
                cleaned_rows.append(snap)
        if cleaned_rows:
            out["symbols"] = cleaned_rows[:5]
    return out or None


def attach_disclaimer(text: str) -> str:
    """Append the standard objective-summary disclaimer within the 500-char limit."""
    base = (text or "").strip()
    if "不构成任何投资建议" in base:
        return base[:500]
    budget = 500 - len(DISCLAIMER) - 1
    if len(base) > budget:
        base = base[: max(0, budget - 1)] + "…" if budget > 0 else ""
    return (base + " " + DISCLAIMER).strip()[:500]


def _fmt_symbol(row: dict[str, Any]) -> str:
    label = row.get("name") or row.get("symbol") or "未知标的"
    if row.get("name") and row.get("symbol"):
        label = f"{row['name']}({row['symbol']})"
    bits: list[str] = []
    if isinstance(row.get("pct"), (int, float)):
        bits.append(f"涨跌幅 {row['pct']:+.2f}%")
    if isinstance(row.get("last"), (int, float)):
        bits.append(f"最新价 {row['last']:.2f}")
    if isinstance(row.get("amount"), (int, float)):
        bits.append(f"成交额 {row['amount']:.0f}元")
    if row.get("industry"):
        bits.append(f"行业 {row['industry']}")
    return label + ("（" + "，".join(bits) + "）" if bits else "")


def build_prev_summary_explain(summary: dict[str, Any]) -> str:
    """Generate a deterministic objective summary from previous-turn statistics."""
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
    if syms:
        if len(syms) >= 2:
            parts.append("前两只标的对比：" + _fmt_symbol(syms[0]) + "；" + _fmt_symbol(syms[1]) + "。")
        parts.append("前 5 只标的快照：" + "；".join(_fmt_symbol(x) for x in syms[:5]) + "。")
    if not parts:
        parts.append("上一轮摘要未包含可统计的标的明细。")

    explicit = "以上仅基于上一轮筛选结果客观汇总，不构成任何投资建议。"
    body = "".join(parts)
    budget = 500 - len(explicit) - 1
    if len(body) > budget:
        body = body[: max(0, budget - 1)] + "…" if budget > 0 else ""
    return (body + " " + explicit).strip()[:500]


def is_followup_stats_question(question: str) -> bool:
    """Return True when the user asks about statistics from the prior result set."""
    return bool(_FOLLOWUP_STATS_RE.search(question)) and not bool(_PREDICTION_RE.search(question))


def finalize_unknown(
    mode: str,
    explain: str | None,
    question: str,
    safe_prev_summary: dict[str, Any] | None,
) -> tuple[str, str | None]:
    """Rewrite unsupported follow-up stats or advice-bearing explanations safely."""
    if safe_prev_summary is None:
        return mode, explain
    if mode == "unsupported" and is_followup_stats_question(question):
        return "explain", build_prev_summary_explain(safe_prev_summary)
    if mode == "explain":
        text = explain or ""
        if not text.strip() or _ADVICE_RE.search(text):
            return "explain", build_prev_summary_explain(safe_prev_summary)
        return "explain", attach_disclaimer(text)
    return mode, explain
