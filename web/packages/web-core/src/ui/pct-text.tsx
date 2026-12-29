import { fmtPct, pctColor } from "@hq/shared";

export interface PctTextProps {
  value: number | null | undefined;
  className?: string;
}

/** 涨跌幅文本（PC/H5 共用）：红涨绿跌平盘灰（@hq/shared MARKET_COLORS），缺值显示占位符 "—"。 */
export function PctText({ value, className = "num" }: PctTextProps) {
  if (value === null || value === undefined || !Number.isFinite(value)) {
    return <span className={className}>—</span>;
  }
  return (
    <span className={className} style={{ fontWeight: 600, color: pctColor(value) }}>
      {fmtPct(value)}
    </span>
  );
}
