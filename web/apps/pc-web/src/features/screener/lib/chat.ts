import type { AIQueryResp, CondNode, ScreenFilters, ScreenSummary } from "@hq/shared";

/** 气泡对话消息（user / assistant）。 */
export interface ChatBubble {
  id: number;
  role: "user" | "assistant";
  text: string;
}

/** 撤回上一轮所需快照：回退条件、过滤、排序并同步结果与对话气泡。 */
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
  const firstIndustry = summary.top_industries?.[0];
  if (firstIndustry) {
    parts.push(`热点行业${firstIndustry.name}(${firstIndustry.count})`);
  }
  const firstHighlight = summary.highlights?.[0];
  if (firstHighlight) parts.push(firstHighlight);
  return parts.join("；").slice(0, 240);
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
