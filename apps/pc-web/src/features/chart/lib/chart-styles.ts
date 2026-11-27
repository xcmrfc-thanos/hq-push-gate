import { MARKET_COLORS } from "@hq/shared";
import type { DeepPartial, Styles } from "klinecharts";

/** K线主题：红涨绿跌（MARKET_COLORS 令牌）+ 随明暗模式联动的网格/文字/十字光标。 */
export function chartStyles(dark: boolean, accent: string): DeepPartial<Styles> {
  const text = dark ? "#9aa4b2" : "#6b7280";
  const gridLine = dark ? "rgba(148,163,184,0.12)" : "rgba(100,116,139,0.14)";
  const { up, down, flat } = MARKET_COLORS;
  return {
    grid: {
      show: true,
      horizontal: { show: true, color: gridLine, size: 1, style: "dashed", dashedValue: [4, 4] },
      vertical: { show: true, color: gridLine, size: 1, style: "dashed", dashedValue: [4, 4] },
    },
    candle: {
      bar: {
        upColor: up,
        downColor: down,
        noChangeColor: flat,
        upBorderColor: up,
        downBorderColor: down,
        noChangeBorderColor: flat,
        upWickColor: up,
        downWickColor: down,
        noChangeWickColor: flat,
      },
    },
    xAxis: { tickText: { color: text }, axisLine: { color: gridLine } },
    yAxis: { tickText: { color: text }, axisLine: { color: gridLine } },
    crosshair: {
      horizontal: { line: { color: gridLine }, text: { color: text } },
      vertical: { line: { color: gridLine }, text: { color: text } },
    },
    indicator: { lines: [{ color: accent, size: 1, style: "solid", dashedValue: [] }] },
  };
}
