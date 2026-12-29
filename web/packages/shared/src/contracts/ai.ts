// AI 选股、筛选器、多轮对话与命中频次预览契约（schema v2，ADR-042；GET /api/v1/ai/meta）。

export interface AIFieldMeta {
  name: string;
  label: string;
  type: "float" | "enum" | "bool";
  gt?: number;
  ge?: number;
  le?: number;
  /** ne/ale：非零/绝对值上限口径（PCT_CHANGE threshold: ne=0, ale=100） */
  ne?: number;
  ale?: number;
  values?: string[];
  required?: boolean;
  default?: unknown;
}

export interface AITypeMeta {
  type: string;
  label: string;
  /** 订阅转换目标（VOLUME_ABOVE/VOLUME_BELOW/PCT_RANGE/AMOUNT_ABOVE/AMPLITUDE_ABOVE/LIMIT_UP → INDICATOR，空串=日频策略雷达专用） */
  rule_type: string;
  scope?: "realtime" | "daily";
  fields: AIFieldMeta[];
}

export interface AISortOption {
  value: string;
  label: string;
}

export interface ScreenFilters {
  exclude_st?: boolean;
  boards?: string[];
  industries?: string[];
  concepts?: string[];
  pe_min?: number;
  pe_max?: number;
  pb_max?: number;
  market_cap_min?: number;
  market_cap_max?: number;
  turnover_min?: number;
  vol_ratio_min?: number;
  main_inflow_min?: number;
  main_inflow_pct_min?: number;
  roe_min?: number;
  score_total_min?: number;
  score_fundamental_min?: number;
  score_capital_min?: number;
  score_news_min?: number;
  score_behavior_min?: number;
}

export interface AIMeta {
  condition_version: number;
  groups: { max_depth: number; max_items: number; subscribable?: boolean };
  sort_options?: AISortOption[];
  filter_options?: {
    boards: Array<{ value: string; label: string }>;
  };
  query_types: AITypeMeta[];
}

export interface AIParseResp {
  condition: Record<string, unknown>;
  explain?: string | null;
  condition_version: number;
}

export interface AIScreenSymbol {
  symbol: string;
  name?: string;
  board?: string;
  market_board?: string;
  industry?: string;
  concepts?: string;
  last: number;
  pct: number;
  volume: number;
  amount?: number;
  /** 全量基本面与日频指标字段（选股表格动态列与模板排序消费） */
  pe_ttm?: number | null;
  pb?: number | null;
  market_cap?: number | null;
  turnover_rate?: number | null;
  volume_ratio?: number | null;
  main_net_inflow?: number | null;
  main_inflow_pct?: number | null;
  roe?: number | null;
  rsi14?: number | null;
  vol_ratio_5d?: number | null;
  consec_up_days?: number | null;
  amplitude?: number | null;
  score_total?: number | null;
  score_fundamental?: number | null;
  score_capital?: number | null;
  score_news?: number | null;
  score_behavior?: number | null;
  hit_reason?: string;
}

export interface ScreenSummary {
  total: number;
  avg_pct: number;
  up_count: number;
  down_count: number;
  total_amount: number;
  top_gainer: { symbol: string; name: string; pct: number } | null;
  top_industries: Array<{ name: string; count: number }>;
  highlights: string[];
  disclaimer: string;
}

/** 多轮对话上一轮摘要的标的快照（后端口径白名单：symbol/name/industry/board/pct/last/amount） */
export interface AIChatPrevSymbol {
  symbol: string;
  name?: string;
  industry?: string;
  board?: string;
  pct?: number;
  last?: number;
  amount?: number;
}

/** 多轮对话上一轮摘要结构化对象（POST /api/v1/ai/chat prev_summary，字段与后端 sanitize_prev_summary 白名单一致） */
export interface AIChatPrevSummary {
  total?: number;
  avg_pct?: number;
  top_industries?: Array<{ name: string; count: number }>;
  symbols?: AIChatPrevSymbol[];
}

export interface AIQueryResp {
  condition: Record<string, unknown>;
  explain?: string | null;
  filters?: ScreenFilters;
  changes?: string;
  symbols: AIScreenSymbol[];
  summary?: ScreenSummary;
  prev_summary?: AIChatPrevSummary | null;
  sort_by?: string;
  market?: string;
  cached?: boolean;
  condition_version: number;
}

/** 近 N 天命中频次预览（POST /api/v1/ai/preview-frequency） */
export interface AIFrequencyPreviewInput {
  condition: Record<string, unknown>;
  filters?: ScreenFilters;
  market?: string;
  days?: number;
}

export interface AIFrequencyPoint {
  date: string;
  hits: number;
}

export interface AIFrequencyPreviewResp {
  days: number;
  avg_daily: number;
  max_daily: number;
  min_daily: number;
  recent: AIFrequencyPoint[];
  note?: string;
}
