import { SCORE_DISCLAIMER, type ScoreHistoryPoint, type SymbolScore } from "@hq/shared";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Tag } from "antd-mobile";
import { useState } from "react";
import { api } from "@/shared/api";

/** 4 维度客观评分数值集合（供选股列表卡片与详情页统一复用）。 */
export interface ScoreValues {
  total?: number | null;
  fundamental?: number | null;
  capital?: number | null;
  news?: number | null;
  behavior?: number | null;
}

const DIMENSION_META: ReadonlyArray<{
  key: keyof ScoreValues;
  shortLabel: string;
  fullLabel: string;
  hint?: string;
}> = [
  { key: "total", shortLabel: "综合", fullLabel: "综合评分" },
  { key: "fundamental", shortLabel: "基", fullLabel: "基本面" },
  { key: "capital", shortLabel: "资", fullLabel: "资金面" },
  { key: "news", shortLabel: "消", fullLabel: "消息面" },
  { key: "behavior", shortLabel: "股", fullLabel: "历史股性", hint: "中性波动/活跃度画像" },
];

const FACTOR_SECTION_LABELS: Record<string, string> = {
  fundamental: "基本面因子",
  capital: "资金面因子",
  news: "消息面因子",
  behavior: "历史股性（中性波动/活跃度画像）",
};

const HIDDEN_FACTOR_KEYS = new Set(["score_date", "method", "weights", "disclaimer", "nature", "sub_scores", "scope"]);

const FACTOR_KEY_LABELS: Record<string, string> = {
  roe: "ROE",
  pe_ttm: "PE(TTM)",
  pb: "PB",
  market_cap: "总市值",
  non_st: "非ST",
  net_1d: "1日净流入",
  net_3d: "3日净流入",
  net_5d: "5日净流入",
  pct_1d: "1日净流入占比",
  pct_3d: "3日净流入占比",
  pct_5d: "5日净流入占比",
  vol_ratio_5d: "5日量比",
  turnover_rate: "换手率",
  baseline: "中性基准",
  delta: "规则修正",
  positive_count: "偏多公告数",
  negative_count: "偏空公告数",
  neutral_count: "中性公告数",
  event_count: "公告总数",
  bars: "样本交易日",
  volatility: "波动率",
  max_drawdown: "最大回撤",
  avg_amplitude: "平均振幅",
  limit_up_days: "涨停活跃天数",
  volume_stability: "量能稳定度",
};

function isValidScore(value: number | null | undefined): value is number {
  return typeof value === "number" && Number.isFinite(value);
}

function fmtScore(value: number): string {
  return Number.isInteger(value) ? String(value) : value.toFixed(1);
}

function fmtFactorValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "boolean") return value ? "是" : "否";
  if (typeof value === "number")
    return Number.isFinite(value) ? (Number.isInteger(value) ? String(value) : value.toFixed(2)) : "—";
  if (typeof value === "string") return value;
  if (Array.isArray(value)) return `${value.length} 项`;
  return JSON.stringify(value);
}

export function hasAnyScore(scores: ScoreValues): boolean {
  return (
    isValidScore(scores.total) ||
    isValidScore(scores.fundamental) ||
    isValidScore(scores.capital) ||
    isValidScore(scores.news) ||
    isValidScore(scores.behavior)
  );
}

function badgeBorderColor(key: keyof ScoreValues, value: number): string {
  if (key === "behavior") return "#64748b";
  if (value >= 75) return "#1677ff";
  if (value >= 50) return "#475569";
  return "#94a3b8";
}

/** 紧凑 4 维度客观评分徽章（综合 / 基 / 资 / 消 / 股），历史股性保持中性客观标识。 */
export function ScoreBadges({ scores }: { scores: ScoreValues }) {
  const items = DIMENSION_META.filter((d) => isValidScore(scores[d.key]));
  if (items.length === 0) return null;

  return (
    <div data-testid="score-badges" style={{ display: "flex", gap: 4, flexWrap: "wrap", alignItems: "center" }}>
      {items.map((d) => {
        const value = scores[d.key];
        if (!isValidScore(value)) return null;
        const border = badgeBorderColor(d.key, value);
        return (
          <Tag
            key={d.key}
            fill="outline"
            style={{
              fontSize: 11,
              fontWeight: d.key === "total" ? 600 : 400,
              color: d.key === "behavior" ? "#475569" : border,
              borderColor: border,
            }}
            aria-label={d.hint ? `${d.fullLabel}（${d.hint}） ${fmtScore(value)}` : `${d.fullLabel} ${fmtScore(value)}`}
          >
            {d.shortLabel} {fmtScore(value)}
          </Tag>
        );
      })}
    </div>
  );
}

function isPlainRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function renderFactorEntries(record: Record<string, unknown>) {
  return Object.entries(record).filter(
    ([k, v]) => !HIDDEN_FACTOR_KEYS.has(k) && v !== undefined && !Array.isArray(v) && !isPlainRecord(v),
  );
}

function ScoreFactorSections({ factors }: { factors?: Record<string, unknown> }) {
  if (!factors || Object.keys(factors).length === 0) {
    return <div style={{ fontSize: 12, color: "#64748b" }}>暂无详细因子明细</div>;
  }

  const nestedKeys = Object.keys(FACTOR_SECTION_LABELS).filter((k) => isPlainRecord(factors[k]));
  if (nestedKeys.length > 0) {
    return (
      <div style={{ display: "flex", flexDirection: "column", gap: 6 }}>
        {nestedKeys.map((sectionKey) => {
          const section = factors[sectionKey];
          if (!isPlainRecord(section)) return null;
          const entries = renderFactorEntries(section);
          if (entries.length === 0) return null;
          return (
            <div key={sectionKey} style={{ background: "#f8fafc", borderRadius: 6, padding: "6px 8px" }}>
              <div style={{ fontSize: 12, fontWeight: 600, color: "#334155", marginBottom: 4 }}>
                {FACTOR_SECTION_LABELS[sectionKey] ?? sectionKey}
              </div>
              <div style={{ display: "flex", flexWrap: "wrap", gap: "4px 10px", fontSize: 11, color: "#475569" }}>
                {entries.map(([k, v]) => (
                  <span key={k} className="num">
                    {FACTOR_KEY_LABELS[k] ?? k}: {fmtFactorValue(v)}
                  </span>
                ))}
              </div>
            </div>
          );
        })}
      </div>
    );
  }

  const flatEntries = renderFactorEntries(factors);
  if (flatEntries.length === 0) {
    return <div style={{ fontSize: 12, color: "#64748b" }}>暂无详细因子明细</div>;
  }
  return (
    <div style={{ display: "flex", flexWrap: "wrap", gap: "4px 10px", fontSize: 11, color: "#475569" }}>
      {flatEntries.map(([k, v]) => (
        <span key={k} className="num">
          {FACTOR_KEY_LABELS[k] ?? k}: {fmtFactorValue(v)}
        </span>
      ))}
    </div>
  );
}

function ScoreTrendSparkline({ history }: { history: readonly ScoreHistoryPoint[] }) {
  if (history.length < 2) return null;
  const width = 260;
  const height = 44;
  const pad = 4;
  const values = history.map((p) => p.total_score);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = max - min || 1;
  const points = history
    .map((p, idx) => {
      const x = pad + (idx / (history.length - 1)) * (width - pad * 2);
      const y = pad + ((max - p.total_score) / span) * (height - pad * 2);
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");

  return (
    <div style={{ marginTop: 8 }}>
      <div style={{ fontSize: 11, color: "#64748b", marginBottom: 2 }}>近 {history.length} 日综合评分走势</div>
      <svg
        role="img"
        aria-label="综合评分走势"
        viewBox={`0 0 ${width} ${height}`}
        style={{ width: "100%", height: 48, display: "block", background: "#f8fafc", borderRadius: 6 }}
      >
        <polyline fill="none" stroke="#2563eb" strokeWidth={1.5} points={points} />
      </svg>
    </div>
  );
}

function scoreToValues(score: SymbolScore): ScoreValues {
  return {
    total: score.total_score,
    fundamental: score.fundamental_score,
    capital: score.capital_score,
    news: score.news_score,
    behavior: score.behavior_score,
  };
}

/** 选股卡片内按需展开的 4 维度因子明细面板。 */
export function ScreenerScoreDetail({ market, symbol }: { market: string; symbol: string }) {
  const query = useQuery({
    queryKey: ["ai", "score", market, symbol, 30],
    queryFn: ({ signal }) => api.aiGetSymbolScore(market, symbol, 30, { signal }),
    staleTime: 60_000,
    retry: false,
  });

  if (query.isPending) {
    return <div style={{ fontSize: 12, color: "#64748b", marginTop: 6 }}>正在加载因子明细…</div>;
  }
  if (query.isError || !query.data) {
    return (
      <div style={{ fontSize: 12, color: "#64748b", marginTop: 6 }}>
        暂无该标的详细因子数据
        <div style={{ fontSize: 11, color: "#94a3b8", marginTop: 4 }}>{SCORE_DISCLAIMER}</div>
      </div>
    );
  }

  const score = query.data;
  return (
    <div
      data-testid="score-factor-breakdown"
      style={{ marginTop: 6, padding: 8, background: "#f8fafc", borderRadius: 6, border: "1px solid #e2e8f0" }}
    >
      <div style={{ fontSize: 11, color: "#475569", marginBottom: 6 }}>
        数据日期：{score.trade_date || "—"} · 历史股性为中性波动/活跃度画像
      </div>
      <ScoreFactorSections factors={score.factors} />
      <div style={{ fontSize: 11, color: "#94a3b8", marginTop: 6 }}>{score.disclaimer ?? SCORE_DISCLAIMER}</div>
    </div>
  );
}

/** 轻量 K 线页 4 维度客观评分卡片：拉取 /api/v1/ai/scores，缺失或异常时优雅空态。 */
export function SymbolScoreCard({ market, symbol }: { market: string; symbol: string }) {
  const [expanded, setExpanded] = useState(false);
  const query = useQuery({
    queryKey: ["ai", "score", market, symbol, 30],
    queryFn: ({ signal }) => api.aiGetSymbolScore(market, symbol, 30, { signal }),
    staleTime: 60_000,
    retry: false,
  });

  if (query.isPending) {
    return (
      <Card title="4 维度客观评分" style={{ marginTop: 12 }}>
        <div style={{ fontSize: 12, color: "#64748b" }}>评分加载中…</div>
      </Card>
    );
  }

  if (query.isError || !query.data) {
    return (
      <Card title="4 维度客观评分" style={{ marginTop: 12 }}>
        <div data-testid="score-empty" style={{ fontSize: 12, color: "#64748b" }}>
          暂无该标的客观评分数据
        </div>
        <div style={{ fontSize: 11, color: "#94a3b8", marginTop: 8 }}>{SCORE_DISCLAIMER}</div>
      </Card>
    );
  }

  const score = query.data;
  const scores = scoreToValues(score);
  const history = score.history ?? [];

  return (
    <Card
      title="4 维度客观评分"
      extra={
        <Button size="mini" fill="outline" onClick={() => setExpanded((v) => !v)}>
          {expanded ? "收起明细" : "展开明细"}
        </Button>
      }
      style={{ marginTop: 12 }}
    >
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", gap: 8, flexWrap: "wrap" }}>
        <ScoreBadges scores={scores} />
        <span style={{ fontSize: 11, color: "#64748b" }}>{score.trade_date || "—"}</span>
      </div>
      <div style={{ fontSize: 11, color: "#64748b", marginTop: 6 }}>
        历史股性：中性波动/活跃度画像（不代表涨跌方向）
      </div>
      {history.length >= 2 && <ScoreTrendSparkline history={history} />}
      {expanded && (
        <div data-testid="score-factor-breakdown" style={{ marginTop: 8 }}>
          <ScoreFactorSections factors={score.factors} />
        </div>
      )}
      <div data-testid="score-disclaimer" style={{ fontSize: 11, color: "#94a3b8", marginTop: 8 }}>
        {score.disclaimer ?? SCORE_DISCLAIMER}
      </div>
    </Card>
  );
}
