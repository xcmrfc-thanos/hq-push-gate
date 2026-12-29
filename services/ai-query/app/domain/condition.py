"""Whitelist condition model (domain layer, docs/architecture/03-data-and-contracts.md).

Canonical contracts:
- Common overlay fields ``once`` / ``session`` / ``expire_at`` are omitted when unset.
- ``PCT_CHANGE`` normalizes negative thresholds into positive magnitude + ``direction="down"``.
- ``limit=true`` requires an explicit direction (``up`` or ``down``).
- ``ConditionGroup`` (``all`` / ``any``) allows nesting depth up to 2 and 1..10 items per group.
- LLM output must parse into these bounded models before reaching SQL compilers.
"""
from __future__ import annotations

import hashlib
import json
from typing import Literal

from pydantic import BaseModel, Field, field_validator, model_validator

# 数值边界：防止 NaN/极端值进入 SQL 与无意义查询
MAX_PRICE = 1_000_000.0
MAX_PCT = 100.0
MAX_VOLUME = 1e12
MAX_AMOUNT = 1e15  # 单股单 tick 成交额上限

Direction = Literal["up", "down", "both"]
Session = Literal["open", "close", "all"]


class _Overlay(BaseModel):
    """Common optional overlay fields applicable to any condition type."""

    once: bool | None = None
    session: Session | None = None
    expire_at: int | None = Field(default=None, ge=1)  # 毫秒时间戳


class PriceAbove(_Overlay):
    type: Literal["PRICE_ABOVE"] = "PRICE_ABOVE"
    threshold: float = Field(gt=0, le=MAX_PRICE)


class PriceBelow(_Overlay):
    type: Literal["PRICE_BELOW"] = "PRICE_BELOW"
    threshold: float = Field(gt=0, le=MAX_PRICE)


class PriceRange(_Overlay):
    type: Literal["PRICE_RANGE"] = "PRICE_RANGE"
    low: float = Field(gt=0, le=MAX_PRICE)
    high: float = Field(gt=0, le=MAX_PRICE)

    @field_validator("high")
    @classmethod
    def _high_gt_low(cls, v: float, info) -> float:
        low = info.data.get("low")
        if low is not None and v <= low:
            raise ValueError("high must be greater than low")
        return v


class PctChange(_Overlay):
    type: Literal["PCT_CHANGE"] = "PCT_CHANGE"
    # 规范形恒为正幅值（|threshold| ∈ (0, 100]）；负数输入由 _canonicalize 归一化为 down
    threshold: float = Field(le=MAX_PCT)
    direction: Direction | None = None
    limit: bool | None = None  # 涨跌停预警：触发线由 Flink 按板块推导（threshold 为查询筛选幅值）

    @field_validator("threshold")
    @classmethod
    def _bounded_nonzero(cls, v: float) -> float:
        if not 0 < abs(v) <= MAX_PCT:
            raise ValueError("threshold must be non-zero with |threshold| <= 100")
        return v

    @model_validator(mode="after")
    def _canonicalize(self) -> PctChange:
        # 负值 ≡ 跌幅别名：归一化为正幅值 + direction=down（与 Flink 幅值+方向语义对齐）
        if self.threshold < 0:
            if self.direction == "up":
                raise ValueError("negative threshold conflicts with direction='up'")
            self.direction = "down"
            self.threshold = abs(self.threshold)
        if self.limit and self.direction in (None, "both"):
            raise ValueError("limit=true requires explicit direction 'up' or 'down'")
        return self


class VolumeAbove(_Overlay):
    type: Literal["VOLUME_ABOVE"] = "VOLUME_ABOVE"
    threshold: float = Field(gt=0, le=MAX_VOLUME)
    # Rule mapping: ruleType=INDICATOR, condition={"indicator":"VOLUME","op":">","value":threshold}


class VolumeBelow(_Overlay):
    type: Literal["VOLUME_BELOW"] = "VOLUME_BELOW"
    threshold: float = Field(gt=0, le=MAX_VOLUME)


class PctRange(_Overlay):
    type: Literal["PCT_RANGE"] = "PCT_RANGE"
    low_pct: float = Field(ge=-MAX_PCT, le=MAX_PCT)
    high_pct: float = Field(ge=-MAX_PCT, le=MAX_PCT)
    direction: Direction | None = None

    @model_validator(mode="after")
    def _check_range(self) -> PctRange:
        if self.low_pct >= self.high_pct:
            raise ValueError("low_pct must be less than high_pct")
        return self


class AmountAbove(_Overlay):
    type: Literal["AMOUNT_ABOVE"] = "AMOUNT_ABOVE"
    threshold: float = Field(gt=0, le=MAX_AMOUNT)


# Daily technical indicator / pattern conditions (backed by stock_daily_indicator)

class MaBull(_Overlay):
    """均线多头排列（MA5 > MA10 > MA20 且收盘站上 MA5）。"""
    type: Literal["MA_BULL"] = "MA_BULL"


class MacdGolden(_Overlay):
    """MACD 金叉（DIF 上穿 DEA）。"""
    type: Literal["MACD_GOLDEN"] = "MACD_GOLDEN"


class RsiBelow(_Overlay):
    """RSI14 超卖阈值（rsi14 <= threshold）。"""
    type: Literal["RSI_BELOW"] = "RSI_BELOW"
    threshold: float = Field(gt=0, lt=100)


class RsiAbove(_Overlay):
    """RSI14 强势/超买阈值（rsi14 >= threshold）。"""
    type: Literal["RSI_ABOVE"] = "RSI_ABOVE"
    threshold: float = Field(gt=0, lt=100)


class NewHigh(_Overlay):
    """收盘创近 N 日新高（period ∈ {20, 60}）。"""
    type: Literal["NEW_HIGH"] = "NEW_HIGH"
    period: Literal[20, 60] = 20

    @field_validator("period", mode="before")
    @classmethod
    def _coerce_period(cls, v):
        if isinstance(v, str) and v.isdigit():
            return int(v)
        return v


class ConsecUp(_Overlay):
    """连续上涨天数 >= days（2..20）。"""
    type: Literal["CONSEC_UP"] = "CONSEC_UP"
    days: int = Field(ge=2, le=20)


class AboveMa(_Overlay):
    """收盘站上 N 日均线（N ∈ {5, 10, 20, 60}）。"""
    type: Literal["ABOVE_MA"] = "ABOVE_MA"
    period: Literal[5, 10, 20, 60] = 20

    @field_validator("period", mode="before")
    @classmethod
    def _coerce_period(cls, v):
        if isinstance(v, str) and v.isdigit():
            return int(v)
        return v


class VolRatioAbove(_Overlay):
    """5 日放量倍数 >= threshold（0 < threshold <= 100）。"""
    type: Literal["VOL_RATIO_ABOVE"] = "VOL_RATIO_ABOVE"
    threshold: float = Field(gt=0, le=MAX_PCT)


class AmplitudeAbove(_Overlay):
    """日内振幅 >= threshold%（0 < threshold <= 100）。"""
    type: Literal["AMPLITUDE_ABOVE"] = "AMPLITUDE_ABOVE"
    threshold: float = Field(gt=0, le=MAX_PCT)


class ConsecDown(_Overlay):
    """连续下跌天数 >= days（2..20）。"""
    type: Literal["CONSEC_DOWN"] = "CONSEC_DOWN"
    days: int = Field(ge=2, le=20)


class MacdDeath(_Overlay):
    """MACD 死叉（DIF 下穿 DEA）。"""
    type: Literal["MACD_DEATH"] = "MACD_DEATH"


class LimitUp(_Overlay):
    """涨停（默认 9.8%，可按板块覆盖阈值兼容不同涨跌幅限制）。"""
    type: Literal["LIMIT_UP"] = "LIMIT_UP"
    threshold: float = Field(default=9.8, gt=0, le=MAX_PCT)


BoardCode = Literal["MAIN", "CHINEXT", "STAR", "BSE"]


class ScoreWeights(BaseModel):
    """Optional 4D objective score weights (auto-normalized during screening)."""

    fundamental: float = Field(default=25.0, ge=0.0, le=100.0)
    capital: float = Field(default=25.0, ge=0.0, le=100.0)
    news: float = Field(default=25.0, ge=0.0, le=100.0)
    behavior: float = Field(default=25.0, ge=0.0, le=100.0)


class ScreenFilters(BaseModel):
    """Parameterized static, fundamental, board, concept, fund-flow, and 4D score filters."""

    exclude_st: bool | None = None
    boards: list[BoardCode] | None = Field(default=None, max_length=4)
    industries: list[str] | None = Field(default=None, max_length=10)
    concepts: list[str] | None = Field(default=None, max_length=10)
    pe_min: float | None = Field(default=None, ge=-10000, le=100000)
    pe_max: float | None = Field(default=None, gt=0, le=100000)
    pb_max: float | None = Field(default=None, gt=0, le=10000)
    market_cap_min: float | None = Field(default=None, ge=0, le=MAX_AMOUNT)
    market_cap_max: float | None = Field(default=None, gt=0, le=MAX_AMOUNT)
    turnover_min: float | None = Field(default=None, ge=0, le=100)
    vol_ratio_min: float | None = Field(default=None, gt=0, le=1000)
    main_inflow_min: float | None = Field(default=None, ge=-MAX_AMOUNT, le=MAX_AMOUNT)
    main_inflow_pct_min: float | None = Field(default=None, ge=-100, le=100)
    roe_min: float | None = Field(default=None, ge=-1000, le=1000)
    score_total_min: float | None = Field(default=None, ge=0, le=100)
    score_fundamental_min: float | None = Field(default=None, ge=0, le=100)
    score_capital_min: float | None = Field(default=None, ge=0, le=100)
    score_news_min: float | None = Field(default=None, ge=0, le=100)
    score_behavior_min: float | None = Field(default=None, ge=0, le=100)

    @field_validator("industries", "concepts")
    @classmethod
    def _clean_text_tags(cls, v: list[str] | None) -> list[str] | None:
        if v is None:
            return None
        cleaned = [x.strip()[:32] for x in v if isinstance(x, str) and x.strip()]
        return cleaned or None

    @field_validator("boards")
    @classmethod
    def _dedup_boards(cls, v: list[BoardCode] | None) -> list[BoardCode] | None:
        if not v:
            return None
        return list(dict.fromkeys(v))

    def is_empty(self) -> bool:
        return not any(
            getattr(self, f) is not None
            for f in (
                "exclude_st", "boards", "industries", "concepts", "pe_min", "pe_max", "pb_max",
                "market_cap_min", "market_cap_max", "turnover_min", "vol_ratio_min",
                "main_inflow_min", "main_inflow_pct_min", "roe_min",
                "score_total_min", "score_fundamental_min", "score_capital_min",
                "score_news_min", "score_behavior_min",
            )
        )

    def has_score_filters(self) -> bool:
        return any(
            getattr(self, f) is not None
            for f in (
                "score_total_min", "score_fundamental_min", "score_capital_min",
                "score_news_min", "score_behavior_min",
            )
        )


def parse_filters(raw: dict | ScreenFilters | None) -> ScreenFilters | None:
    if raw is None:
        return None
    if isinstance(raw, ScreenFilters):
        return None if raw.is_empty() else raw
    if not isinstance(raw, dict):
        raise ValueError("filters must be a JSON object")
    if not raw:
        return None
    f = ScreenFilters.model_validate(raw)
    return None if f.is_empty() else f


class UnknownResult(BaseModel):
    """LLM 无法筛选但可以解释的情况（不进入查询）。"""
    type: Literal["UNKNOWN"] = "UNKNOWN"
    mode: Literal["explain", "off_topic", "unsupported"] = "unsupported"
    explain: str | None = None

    @field_validator("explain")
    @classmethod
    def _truncate_explain(cls, v: str | None) -> str | None:
        if isinstance(v, str) and len(v) > 500:
            return v[:500]
        return v


class ConditionShapeError(ValueError):
    """条件结构畸形（如组合组元素不是 JSON 对象）：属于客户端输入错误（400）。"""


Condition = (
    PriceAbove | PriceBelow | PriceRange | PctChange | VolumeAbove | VolumeBelow | PctRange | AmountAbove
    | MaBull | MacdGolden | RsiBelow | RsiAbove | NewHigh | ConsecUp
    | AboveMa | VolRatioAbove | AmplitudeAbove | ConsecDown | MacdDeath | LimitUp
)

_DAILY_INDICATOR_TYPES = frozenset({
    "MA_BULL", "MACD_GOLDEN", "RSI_BELOW", "RSI_ABOVE", "NEW_HIGH", "CONSEC_UP",
    "ABOVE_MA", "VOL_RATIO_ABOVE", "CONSEC_DOWN", "MACD_DEATH",
})


class ConditionGroup(BaseModel):
    """组合条件树：all/any 二选一；子项为叶子或再嵌一层组合（深度限制在 parse_condition 强制）。"""

    all: list[ConditionNode] | None = None
    any: list[ConditionNode] | None = None  # noqa: PIE796


ConditionNode = Condition | ConditionGroup
ConditionGroup.model_rebuild()

_LEAF_MODELS = {
    "PRICE_ABOVE": PriceAbove,
    "PRICE_BELOW": PriceBelow,
    "PRICE_RANGE": PriceRange,
    "PCT_CHANGE": PctChange,
    "VOLUME_ABOVE": VolumeAbove,
    "VOLUME_BELOW": VolumeBelow,
    "PCT_RANGE": PctRange,
    "AMOUNT_ABOVE": AmountAbove,
    "MA_BULL": MaBull,
    "MACD_GOLDEN": MacdGolden,
    "RSI_BELOW": RsiBelow,
    "RSI_ABOVE": RsiAbove,
    "NEW_HIGH": NewHigh,
    "CONSEC_UP": ConsecUp,
    "ABOVE_MA": AboveMa,
    "VOL_RATIO_ABOVE": VolRatioAbove,
    "AMPLITUDE_ABOVE": AmplitudeAbove,
    "CONSEC_DOWN": ConsecDown,
    "MACD_DEATH": MacdDeath,
    "LIMIT_UP": LimitUp,
}


def has_indicator_condition(cond: ConditionNode) -> bool:
    """判断条件树是否包含日频技术指标节点（决定是否联查 stock_daily_indicator）。"""
    if isinstance(cond, ConditionGroup):
        children = cond.all if cond.all is not None else (cond.any or [])
        return any(has_indicator_condition(c) for c in children)
    return cond.type in _DAILY_INDICATOR_TYPES


def has_amplitude_condition(cond: ConditionNode) -> bool:
    """Return True if ``AMPLITUDE_ABOVE`` appears anywhere inside ``cond``."""
    if isinstance(cond, ConditionGroup):
        children = cond.all if cond.all is not None else (cond.any or [])
        return any(has_amplitude_condition(c) for c in children)
    return isinstance(cond, AmplitudeAbove)


def parse_condition(raw: str | dict) -> Condition | ConditionGroup | UnknownResult:
    """解析并校验 LLM 输出；UNKNOWN 返回 UnknownResult（不进查询），其余越界抛 ValueError。"""
    if isinstance(raw, str):
        raw = _extract_json(raw)
    if not isinstance(raw, dict):
        raise ValueError("condition must be a JSON object")
    return _parse_node(raw, depth=1)


def _parse_node(raw: dict, depth: int) -> Condition | ConditionGroup | UnknownResult:
    if not isinstance(raw, dict):
        raise ConditionShapeError("group element must be a JSON object")
    if "type" in raw and ("all" in raw or "any" in raw):
        raise ValueError("ambiguous condition: both 'type' and group keys ('all'/'any')")
    if "type" in raw:
        return _parse_leaf(raw)
    if "all" in raw or "any" in raw:
        keys = [k for k in ("all", "any") if k in raw]
        if len(keys) != 1:
            raise ValueError("group must specify exactly one of 'all'/'any'")
        if depth > 2:
            raise ValueError("condition group nesting exceeds 2 levels")
        items = raw[keys[0]]
        if not isinstance(items, list) or not 1 <= len(items) <= 10:
            raise ValueError("group must be a list of 1..10 conditions")
        children = [_parse_node(item, depth + 1) for item in items]
        return ConditionGroup(**{keys[0]: children})
    raise ValueError("condition must contain 'type' or 'all'/'any'")


def _parse_leaf(raw: dict) -> Condition | UnknownResult:
    ctype = raw.get("type")
    if ctype == "UNKNOWN":
        mode = raw.get("mode", "unsupported")
        if mode not in ("explain", "off_topic", "unsupported"):
            mode = "unsupported"
        return UnknownResult(mode=mode, explain=raw.get("explain"))  # type: ignore[arg-type]
    if ctype == "INDICATOR" or ctype is None:
        raise ValueError("unsupported or unknown condition type")
    model = _LEAF_MODELS.get(ctype)
    if model is None:
        raise ValueError(f"unknown condition type: {ctype!r}")
    return model.model_validate(raw)


def cache_key(question: str) -> str:
    """Return the canonical Redis cache key for a natural-language question."""
    return "aicond:v2:" + hashlib.sha256(question.strip().encode("utf-8")).hexdigest()


def chat_cache_key(prev_state_hash: str, normalized_q: str) -> str:
    """Return the canonical Redis cache key for a multi-turn chat step."""
    payload = f"{prev_state_hash}:{normalized_q}".encode()
    return "aichat:v2:" + hashlib.sha256(payload).hexdigest()


def to_json(cond: Condition | ConditionGroup) -> str:
    return cond.model_dump_json(exclude_none=True)


def _extract_json(text: str) -> dict:
    """从 LLM 文本中容错提取第一个合法 JSON 对象（忽略围栏/解释性前后缀/字符串内大括号）。"""
    decoder = json.JSONDecoder()
    pos = text.find("{")
    while pos != -1:
        try:
            obj, _end = decoder.raw_decode(text, pos)
        except json.JSONDecodeError:
            pos = text.find("{", pos + 1)
            continue
        if isinstance(obj, dict):
            return obj
        pos = text.find("{", pos + 1)
    raise ValueError("no json object in llm output")
