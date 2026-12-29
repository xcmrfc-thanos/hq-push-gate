import {
  computeWeightedScore,
  fmtVol,
  type ScoreDimension,
  type ScoreHistoryPoint,
  type ScoreWeights,
} from "@hq/shared";

export const BEHAVIOR_NEUTRAL_NOTE = "客观历史波动与活跃度特征画像，非涨跌预测";

export interface ScoreDimensionMeta {
  key: ScoreDimension;
  label: string;
  scoreField: "fundamental_score" | "capital_score" | "news_score" | "behavior_score";
  color: string;
  note?: string;
}

export const SCORE_DIMENSIONS: readonly ScoreDimensionMeta[] = [
  { key: "fundamental", label: "基本面", scoreField: "fundamental_score", color: "#1677ff" },
  { key: "capital", label: "资金面", scoreField: "capital_score", color: "#13c2c2" },
  { key: "news", label: "消息面", scoreField: "news_score", color: "#722ed1" },
  {
    key: "behavior",
    label: "历史股性",
    scoreField: "behavior_score",
    color: "#fa8c16",
    note: BEHAVIOR_NEUTRAL_NOTE,
  },
];

export interface FactorBreakdownItem {
  key: string;
  label: string;
  rawText: string;
  percentile?: number;
}

export interface NewsCitationItem {
  date: string;
  title: string;
  category: string;
}

export interface ParsedFactors {
  byDimension: Record<ScoreDimension, FactorBreakdownItem[]>;
  flatItems: FactorBreakdownItem[];
  citations: NewsCitationItem[];
  fundamentalScope?: string;
}

const FACTOR_LABELS: Readonly<Record<string, string>> = {
  roe: "净资产收益率 (ROE)",
  pe_ttm: "市盈率 PE(TTM)",
  pb: "市净率 PB",
  market_cap: "总市值",
  market_cap_stability: "市值规模分位",
  non_st: "非 ST 标识",
  net_1d: "1日主力净流入",
  net_3d: "3日主力净流入",
  net_5d: "5日主力净流入",
  pct_1d: "1日净流入占比",
  pct_3d: "3日净流入占比",
  pct_5d: "5日净流入占比",
  vol_ratio_5d: "5日量比",
  turnover_rate: "换手率",
  baseline: "中性基准分",
  delta: "近7日事件增量",
  event_count: "近7日公告事件数",
  positive_count: "正向事件计数",
  negative_count: "负向事件计数",
  neutral_count: "中性事件计数",
  bars: "历史样本交易日",
  volatility: "日收益波动率",
  max_drawdown: "区间最大回撤",
  avg_amplitude: "日均振幅",
  limit_up_days: "近120日涨停天数",
  volume_stability: "成交量稳定性",
};

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function asFiniteNumber(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

function formatFactorRaw(key: string, value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "boolean") return value ? "是" : "否";
  if (typeof value === "number") {
    if (!Number.isFinite(value)) return "—";
    if (key === "market_cap" || key.startsWith("net_")) {
      const sign = value < 0 ? "-" : "";
      return `${sign}${fmtVol(Math.abs(value))}元`;
    }
    if (
      key === "roe" ||
      key === "turnover_rate" ||
      key === "volatility" ||
      key === "max_drawdown" ||
      key === "avg_amplitude" ||
      key.startsWith("pct_")
    ) {
      return `${value.toFixed(2)}%`;
    }
    if (key === "bars" || key === "limit_up_days" || key.endsWith("_count")) {
      return String(Math.round(value));
    }
    return value.toFixed(2);
  }
  return String(value);
}

function parseDimensionSection(section: unknown): FactorBreakdownItem[] {
  if (!isRecord(section)) return [];
  const subScores = isRecord(section.sub_scores) ? section.sub_scores : {};
  const keys = new Set<string>();
  const skipKeys = new Set(["sub_scores", "scope", "nature", "citations"]);
  for (const k of Object.keys(section)) {
    if (!skipKeys.has(k)) keys.add(k);
  }
  for (const k of Object.keys(subScores)) keys.add(k);

  const items: FactorBreakdownItem[] = [];
  for (const key of keys) {
    const rawVal = section[key];
    const pct = asFiniteNumber(subScores[key]);
    if (rawVal === undefined && pct === undefined) continue;
    items.push({
      key,
      label: FACTOR_LABELS[key] ?? key,
      rawText: formatFactorRaw(key, rawVal),
      ...(pct !== undefined ? { percentile: Math.max(0, Math.min(100, Number(pct.toFixed(1)))) } : {}),
    });
  }
  return items;
}

/** 解析后端 factors（兼容按维度嵌套的 sub_scores 分位结构与平铺键值结构）。 */
export function extractDimensionFactors(factors: Record<string, unknown> | undefined): ParsedFactors {
  const byDimension: Record<ScoreDimension, FactorBreakdownItem[]> = {
    fundamental: [],
    capital: [],
    news: [],
    behavior: [],
  };
  const flatItems: FactorBreakdownItem[] = [];
  const citations: NewsCitationItem[] = [];
  if (!factors) return { byDimension, flatItems, citations };

  let fundamentalScope: string | undefined;
  const metaKeys = new Set(["score_date", "method", "weights", "disclaimer"]);
  const dimKeys = new Set<ScoreDimension>(["fundamental", "capital", "news", "behavior"]);

  for (const dim of dimKeys) {
    const sec = factors[dim];
    if (isRecord(sec)) {
      byDimension[dim] = parseDimensionSection(sec);
      if (dim === "fundamental" && typeof sec.scope === "string") {
        fundamentalScope = sec.scope === "industry" ? "同行业截面分位" : "全市场截面分位";
      }
      if (dim === "news" && Array.isArray(sec.citations)) {
        for (const entry of sec.citations.slice(0, 5)) {
          if (!isRecord(entry)) continue;
          const title = typeof entry.title === "string" ? entry.title.trim() : "";
          if (!title) continue;
          citations.push({
            date: typeof entry.date === "string" ? entry.date : "",
            title,
            category: typeof entry.category === "string" ? entry.category : "neutral",
          });
        }
      }
    }
  }

  for (const [key, value] of Object.entries(factors)) {
    if (metaKeys.has(key) || dimKeys.has(key as ScoreDimension) || isRecord(value) || Array.isArray(value)) {
      continue;
    }
    flatItems.push({
      key,
      label: FACTOR_LABELS[key] ?? key,
      rawText: formatFactorRaw(key, value),
    });
  }

  return { byDimension, flatItems, citations, fundamentalScope };
}

/** 将用户权重归一化为百分比整数之和（用于界面透明展示）。 */
export function normalizeWeightPercents(weights: ScoreWeights): Record<ScoreDimension, number> {
  const safe = (v: number) => (Number.isFinite(v) && v > 0 ? v : 0);
  const f = safe(weights.fundamental);
  const c = safe(weights.capital);
  const n = safe(weights.news);
  const b = safe(weights.behavior);
  const total = f + c + n + b;
  if (total <= 0) return { fundamental: 0, capital: 0, news: 0, behavior: 0 };
  return {
    fundamental: Math.round((f / total) * 100),
    capital: Math.round((c / total) * 100),
    news: Math.round((n / total) * 100),
    behavior: Math.round((b / total) * 100),
  };
}

export interface SparklinePoint {
  date: string;
  value: number;
  x: number;
  y: number;
}

export interface SparklineGeometry {
  points: SparklinePoint[];
  polyline: string;
  min: number;
  max: number;
  latest: number;
  startDate: string;
  endDate: string;
}

/** 基于 30 日走势与当前自定义权重生成紧凑 SVG 折线几何数据。 */
export function buildSparklineGeometry(
  history: readonly ScoreHistoryPoint[] | undefined,
  weights: ScoreWeights,
  width = 320,
  height = 72,
  pad = 8,
): SparklineGeometry | null {
  if (!history || history.length < 2) return null;
  const ordered = [...history].sort((a, b) => a.trade_date.localeCompare(b.trade_date));
  const series = ordered.map((pt) => ({
    date: pt.trade_date,
    value: computeWeightedScore(pt, weights),
  }));
  const values = series.map((s) => s.value);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || 1;
  const innerW = Math.max(width - pad * 2, 1);
  const innerH = Math.max(height - pad * 2, 1);
  const denom = Math.max(series.length - 1, 1);

  const points: SparklinePoint[] = series.map((item, idx) => ({
    date: item.date,
    value: item.value,
    x: Number((pad + (idx / denom) * innerW).toFixed(1)),
    y: Number((pad + innerH - ((item.value - min) / span) * innerH).toFixed(1)),
  }));
  const first = series[0];
  const last = series[series.length - 1];
  if (!first || !last) return null;

  return {
    points,
    polyline: points.map((p) => `${p.x},${p.y}`).join(" "),
    min,
    max,
    latest: last.value,
    startDate: first.date,
    endDate: last.date,
  };
}
