import type {
  AIChatPrevSummary,
  AIChatPrevSymbol,
  AIQueryResp,
  CondNode,
  ScreenFilters,
  ScreenSummary,
} from "@hq/shared";

/** 气泡对话消息（user/assistant）。 */
export interface ChatBubble {
  id: number;
  role: "user" | "assistant";
  text: string;
}

/** 撤回上一轮所需快照：回退 cond / filters / sortBy（并同步结果与对话气泡）。 */
export interface ChatSnapshot {
  cond: CondNode | null;
  filters: ScreenFilters;
  sortBy: string;
  result: AIQueryResp | null;
  bubbles: ChatBubble[];
}

/** 把 result.summary 精简为单行摘要文本，用于对话气泡展示（控制长度且保留盘面上下文）。 */
export function compactSummaryText(summary: ScreenSummary | null | undefined): string | undefined {
  if (!summary) return undefined;
  const parts: string[] = [
    `命中${summary.total}只`,
    `平均涨跌幅${summary.avg_pct.toFixed(2)}%`,
    `涨${summary.up_count}/跌${summary.down_count}`,
  ];
  if (summary.top_gainer) {
    const name = summary.top_gainer.name || summary.top_gainer.symbol;
    parts.push(`领涨${name} ${summary.top_gainer.pct.toFixed(2)}%`);
  }
  if (summary.top_industries?.length) {
    const first = summary.top_industries[0];
    parts.push(`热点行业${first.name}(${first.count})`);
  }
  if (summary.highlights?.length) parts.push(summary.highlights[0] as string);
  return parts.join("；").slice(0, 240);
}

/** 组装结构化白名单 prev_summary（字段与后端 sanitize_prev_summary 一致；前 5 只标的精简字段控制上下文体积）。 */
export function compactSummary(
  result: Pick<AIQueryResp, "summary" | "symbols"> | null | undefined,
): AIChatPrevSummary | undefined {
  const summary = result?.summary;
  if (!summary) return undefined;
  const symbols: AIChatPrevSymbol[] = (result.symbols ?? []).slice(0, 5).map((row) => {
    const snap: AIChatPrevSymbol = { symbol: row.symbol };
    if (row.name) snap.name = row.name;
    if (row.industry) snap.industry = row.industry;
    const board = row.board ?? row.market_board;
    if (board) snap.board = board;
    if (typeof row.pct === "number" && Number.isFinite(row.pct)) snap.pct = row.pct;
    if (typeof row.last === "number" && Number.isFinite(row.last)) snap.last = row.last;
    if (typeof row.amount === "number" && Number.isFinite(row.amount)) snap.amount = row.amount;
    return snap;
  });
  return {
    total: summary.total,
    avg_pct: Number(summary.avg_pct.toFixed(2)),
    top_industries: (summary.top_industries ?? []).slice(0, 3).map(({ name, count }) => ({ name, count })),
    symbols,
  };
}

/** 对话成功后的 AI 气泡文案：变更说明 + 精简盘面汇总 + 客观解释。 */
export function describeAssistantReply(resp: AIQueryResp): string {
  const parts: string[] = [];
  if (resp.changes) parts.push(resp.changes);
  const summary = compactSummaryText(resp.summary);
  if (summary) parts.push(summary);
  if (resp.explain) parts.push(resp.explain);
  if (parts.length === 0) parts.push(`已更新筛选条件，命中 ${resp.symbols.length} 只标的`);
  return parts.join("\n");
}
