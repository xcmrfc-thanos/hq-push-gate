import { fmtPrice } from "@hq/shared";
import { memo, useEffect, useRef, useState } from "react";

type Flash = { dir: "up" | "down"; seq: number } | null;

/**
 * 价格单元格：价格变化时按方向闪烁背景（涨红跌绿），等宽数字避免跳动。
 * seq 作为 key 重建节点，保证连续同向变动也能重新触发 CSS 动画。
 */
export const PriceCell = memo(function PriceCell({ value }: { value: number | undefined }) {
  const prev = useRef(value);
  const [flash, setFlash] = useState<Flash>(null);

  useEffect(() => {
    const before = prev.current;
    prev.current = value;
    if (value === undefined || before === undefined || value === before) return;
    setFlash((f) => ({ dir: value > before ? "up" : "down", seq: (f?.seq ?? 0) + 1 }));
    const t = setTimeout(() => setFlash(null), 650);
    return () => clearTimeout(t);
  }, [value]);

  if (value === undefined) return <span className="num">—</span>;
  return (
    <span key={flash?.seq ?? 0} className={`num price-cell${flash ? ` flash-${flash.dir}` : ""}`}>
      {fmtPrice(value)}
    </span>
  );
});
