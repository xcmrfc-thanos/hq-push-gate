import { fmtPct, pctColor } from "@hq/shared";

/** 涨跌幅文本：红涨绿跌（色值来自 @hq/shared 的 MARKET_COLORS 令牌），缺值显示占位。 */
export function PctText({ value }: { value: number | undefined }) {
  if (value === undefined || Number.isNaN(value)) return <span className="num">—</span>;
  return (
    <span className="num" style={{ fontWeight: 600, color: pctColor(value) }}>
      {fmtPct(value)}
    </span>
  );
}
