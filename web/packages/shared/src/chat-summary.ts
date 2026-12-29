// 多轮对话选股上一轮摘要白名单压缩（PC/H5 共用，与后端 sanitize_prev_summary 口径严格一致）。
import type { AIChatPrevSummary, AIChatPrevSymbol, AIQueryResp } from "./contracts/ai";

const MAX_SYMBOLS = 5;
const MAX_INDUSTRIES = 3;

/**
 * 将上一轮选股结果压缩为结构化白名单 prev_summary（前 5 只标的精简字段、前 3 个热点行业）。
 * 无 summary 时返回 undefined；过滤非有限数值，绝不发送原始字符串。
 */
export function compactPrevSummary(
  result: Pick<AIQueryResp, "summary" | "symbols"> | null | undefined,
): AIChatPrevSummary | undefined {
  const summary = result?.summary;
  if (!summary) return undefined;

  const symbols: AIChatPrevSymbol[] = (result.symbols ?? []).slice(0, MAX_SYMBOLS).map((row) => {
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

  const avgPct = Number.isFinite(summary.avg_pct) ? Number(summary.avg_pct.toFixed(2)) : undefined;

  return {
    total: summary.total,
    ...(avgPct !== undefined ? { avg_pct: avgPct } : {}),
    top_industries: (summary.top_industries ?? []).slice(0, MAX_INDUSTRIES).map(({ name, count }) => ({ name, count })),
    symbols,
  };
}
