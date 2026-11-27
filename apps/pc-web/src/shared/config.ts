import { DEMO_SYMBOLS, joinSymbol } from "@hq/shared";

/** K 线页默认标的 */
export const DEFAULT_CHART_SYMBOL = joinSymbol("A_SHARE", DEMO_SYMBOLS[0] ?? "600000");
