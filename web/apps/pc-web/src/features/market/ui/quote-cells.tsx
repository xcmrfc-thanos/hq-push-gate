import { fmtVol } from "@hq/shared";
import { PctText } from "@hq/web-core";
import { memo } from "react";
import { useQuote } from "@/shared/api";
import { quoteAmount } from "../lib/market-sort";
import { PriceCell } from "./price-cell";

interface SymbolCellProps {
  symbolKey: string;
}

/** 细粒度订阅单标的最新价，避免行情高频推送引发整表重渲染。 */
export const SymbolPriceCell = memo(function SymbolPriceCell({ symbolKey }: SymbolCellProps) {
  const quote = useQuote(symbolKey);
  return <PriceCell value={quote?.last} />;
});

/** 细粒度订阅单标的涨跌幅。 */
export const SymbolPctCell = memo(function SymbolPctCell({ symbolKey }: SymbolCellProps) {
  const quote = useQuote(symbolKey);
  return <PctText value={quote?.pct} />;
});

/** 细粒度订阅单标的成交额。 */
export const SymbolAmountCell = memo(function SymbolAmountCell({ symbolKey }: SymbolCellProps) {
  const quote = useQuote(symbolKey);
  const amount = quoteAmount(quote);
  return <span className="num">{amount === undefined ? "—" : fmtVol(amount)}</span>;
});

/** 细粒度订阅单标的成交量。 */
export const SymbolVolumeCell = memo(function SymbolVolumeCell({ symbolKey }: SymbolCellProps) {
  const quote = useQuote(symbolKey);
  return <span className="num">{quote ? fmtVol(quote.vol) : "—"}</span>;
});

/** 细粒度订阅单标的更新时间。 */
export const SymbolUpdatedAtCell = memo(function SymbolUpdatedAtCell({ symbolKey }: SymbolCellProps) {
  const quote = useQuote(symbolKey);
  return <>{quote ? new Date(quote.ts).toLocaleTimeString() : "等待推送"}</>;
});
