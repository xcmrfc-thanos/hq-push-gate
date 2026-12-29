// 市场、标的键与涨跌配色（契约对齐 docs/architecture/03-data-and-contracts.md §6/§7）。

/** 市场（与 hqv1.Market 字符串名一致） */
export const MARKETS = ["A_SHARE", "HK", "US", "CRYPTO"] as const;
export type Market = (typeof MARKETS)[number];

export const MARKET_LABELS: Record<Market, string> = {
  A_SHARE: "A股",
  HK: "港股",
  US: "美股",
  CRYPTO: "加密",
};

export function marketLabel(market: string): string {
  return MARKET_LABELS[market as Market] ?? market;
}

/** 演示自选池：模拟行情源（bench/tick-source）生成的标的代码。 */
export const DEMO_SYMBOLS: readonly string[] = Array.from({ length: 10 }, (_, i) => `60000${i}`);

/** "A_SHARE:600000" -> { market, symbol } */
export function splitSymbol(key: string): { market: string; symbol: string } {
  const i = key.indexOf(":");
  if (i < 0) return { market: "", symbol: key };
  return { market: key.slice(0, i), symbol: key.slice(i + 1) };
}

/** { market, symbol } -> "A_SHARE:600000" */
export function joinSymbol(market: string, symbol: string): string {
  return `${market}:${symbol}`;
}

/** 去除市场前缀（"A_SHARE:600000" -> "600000"；裸代码原样 trim 返回）。 */
export function stripMarketPrefix(raw: string): string {
  const trimmed = raw.trim();
  const i = trimmed.indexOf(":");
  return i >= 0 ? trimmed.slice(i + 1).trim() : trimmed;
}

/** 统一规整为 "MARKET:code" 键：已带前缀时清理空白，裸代码拼上 fallbackMarket（默认 A_SHARE）。空串返回 ""。 */
export function normalizeSymbolKey(raw: string, fallbackMarket: string = "A_SHARE"): string {
  const trimmed = raw.trim();
  if (!trimmed) return "";
  const i = trimmed.indexOf(":");
  if (i > 0) {
    const market = trimmed.slice(0, i).trim();
    const code = trimmed.slice(i + 1).trim();
    if (!code) return "";
    return joinSymbol(market || fallbackMarket, code);
  }
  const code = i === 0 ? trimmed.slice(1).trim() : trimmed;
  if (!code) return "";
  return joinSymbol(fallbackMarket, code);
}

/** 标的展示标签：去前缀后拼接可选名称（如 "600519 贵州茅台"）。 */
export function formatSymbolLabel(symbol: string, name?: string | null): string {
  const code = stripMarketPrefix(symbol);
  const cleanName = name?.trim();
  if (!code) return cleanName ?? "";
  return cleanName ? `${code} ${cleanName}` : code;
}

/** 涨跌配色令牌（A 股习惯：红涨绿跌平盘灰）。组件一律经此取色，不写死色值。 */
export const MARKET_COLORS = {
  up: "#cf1322",
  down: "#3f8600",
  flat: "#8c8c8c",
} as const;

export function pctColor(pct: number): string {
  if (pct > 0) return MARKET_COLORS.up;
  if (pct < 0) return MARKET_COLORS.down;
  return MARKET_COLORS.flat;
}
