import type { AIScreenSymbol } from "@hq/shared";
import { describe, expect, it } from "vitest";
import { autoVisibleColumnKeys, buildScreenerCsv, EXTRA_COLUMNS, formatExtraCell } from "./table-columns";

const row: AIScreenSymbol = {
  symbol: "600519",
  name: "贵州茅台",
  last: 1688,
  pct: 3.25,
  volume: 100000,
  amount: 168800000,
  pe_ttm: 28.5,
  pb: 8.2,
  market_cap: 50000000000,
  turnover_rate: 0.42,
  main_net_inflow: 500000000,
  roe: 31.2,
  rsi14: 62.4,
  volume_ratio: 1.85,
  consec_up_days: 3,
  amplitude: 4.2,
  hit_reason: "涨幅 ≥ 3%",
};

describe("screener dynamic table columns", () => {
  it("按命中条件与过滤自动推导扩展列（条件/过滤叠加去重）", () => {
    expect(
      autoVisibleColumnKeys(
        { all: [{ type: "MAIN_INFLOW_ABOVE" }, { type: "CONSEC_UP", days: 3 }] },
        { pe_max: 20, roe_min: 15, vol_ratio_min: 1.5 },
      ),
    ).toEqual(["pe_ttm", "main_inflow", "roe", "volume_ratio", "consec_up_days"]);

    expect(autoVisibleColumnKeys({ type: "RSI_BELOW", threshold: 30 }, {})).toEqual(["rsi14"]);
    expect(autoVisibleColumnKeys(null, { pb_max: 3, market_cap_min: 100000000 })).toEqual(["pb", "market_cap"]);
  });

  it("扩展列展示格式化缺失值兜底", () => {
    expect(formatExtraCell("pe_ttm", row)).toBe("28.50");
    expect(formatExtraCell("market_cap", row)).toBe("500.00亿元");
    expect(formatExtraCell("main_inflow", row)).toBe("5.00亿元");
    expect(formatExtraCell("turnover_rate", row)).toBe("0.42%");
    expect(formatExtraCell("roe", row)).toBe("31.20%");
    expect(formatExtraCell("consec_up_days", row)).toBe("3天");
    expect(formatExtraCell("amplitude", { ...row, amplitude: null })).toBe("—");
    expect(formatExtraCell("main_inflow", { ...row, main_net_inflow: -500000000 })).toBe("-5.00亿元");
    expect(EXTRA_COLUMNS).toHaveLength(10);
  });

  it("CSV 导出包含基础列与当前可见扩展列，带 BOM 与公式注入防护", () => {
    const csv = buildScreenerCsv([{ ...row, name: "=1+1" }], ["pe_ttm", "main_inflow", "consec_up_days"]);
    expect(csv.startsWith("\uFEFF")).toBe(true);
    const [header, line] = csv.slice(1).split("\n");
    expect(header).toBe("代码,名称,最新价,涨跌幅(%),成交额,成交量,命中依据,PE(TTM),主力净流入,连涨");
    expect(line).toContain("'=1+1");
    expect(line).toContain("28.5");
    expect(line).toContain("500000000");
  });
});
