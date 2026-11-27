import { fmtPct, pctColor } from "@hq/shared";

export function PctText({ value }: { value: number | undefined }) {
  if (value === undefined || Number.isNaN(value)) return <span className="num">—</span>;
  return (
    <span className="num" style={{ fontWeight: 600, color: pctColor(value) }}>
      {fmtPct(value)}
    </span>
  );
}
