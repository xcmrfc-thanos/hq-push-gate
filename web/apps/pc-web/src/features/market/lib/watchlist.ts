import { DEMO_SYMBOLS, joinSymbol, type Market, type QuoteSearchItem, splitSymbol } from "@hq/shared";

/** 各市场合法示例标的（A 股 6 位、港股 5 位、美股代码、加密交易对），避免跨市场拼错代码。 */
export const MARKET_DEMO_SYMBOLS: Record<Market, readonly string[]> = {
  A_SHARE: DEMO_SYMBOLS,
  HK: ["00700", "09988", "03690", "00005", "01810", "02318"],
  US: ["AAPL", "MSFT", "NVDA", "TSLA", "AMZN", "GOOGL"],
  CRYPTO: ["BTC-USDT", "ETH-USDT", "SOL-USDT", "BNB-USDT", "XRP-USDT"],
};

export type Watchlist = Record<Market, string[]>;

export function createInitialWatchlist(): Watchlist {
  return {
    A_SHARE: [...MARKET_DEMO_SYMBOLS.A_SHARE],
    HK: [...MARKET_DEMO_SYMBOLS.HK],
    US: [...MARKET_DEMO_SYMBOLS.US],
    CRYPTO: [...MARKET_DEMO_SYMBOLS.CRYPTO],
  };
}

/** 搜索结果统一转成 "MARKET:code" 键：优先用后端 market，缺失时回落到当前市场。 */
export function searchItemKey(item: QuoteSearchItem, fallbackMarket: Market): string {
  const raw = (item.symbol || item.code || "").trim();
  if (!raw) return "";
  if (raw.includes(":")) return raw;
  const itemMarket = (item.market as Market | undefined) ?? fallbackMarket;
  return joinSymbol(itemMarket, raw);
}

/** 按市场追加自选（去重），未知市场或空代码保持原列表不变。 */
export function addWatchSymbol(watchlist: Watchlist, key: string): Watchlist {
  const { market, symbol } = splitSymbol(key);
  if (!symbol || !(market in watchlist)) return watchlist;
  const target = market as Market;
  if (watchlist[target].includes(symbol)) return watchlist;
  return { ...watchlist, [target]: [...watchlist[target], symbol] };
}
