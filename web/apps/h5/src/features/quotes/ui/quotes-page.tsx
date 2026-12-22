import { DEMO_SYMBOLS, fmtPrice, fmtVol, joinSymbol } from "@hq/shared";
import { List, PullToRefresh } from "antd-mobile";
import { useNavigate } from "react-router-dom";
import { realtime, useQuoteSubscription, useQuotes } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";

const KEYS = DEMO_SYMBOLS.map((s) => joinSymbol("A_SHARE", s));

/** 行情：WS 推送为主；下拉刷新走 REST 快照校准（实时层统一处理，乱序按 ts 取新）。 */
export function QuotesPage() {
  const nav = useNavigate();
  useQuoteSubscription(KEYS);
  const quotes = useQuotes(KEYS);

  return (
    <div className="fade-in">
      <PullToRefresh onRefresh={() => realtime.refreshSnapshots(KEYS)}>
        <List header="实时行情 · 下拉刷新">
          {KEYS.map((key, i) => {
            const q = quotes[i];
            return (
              <List.Item
                key={key}
                clickable
                arrowIcon
                extra={<PctText value={q?.pct} />}
                description={q ? `成交量 ${fmtVol(q.vol)} · ${new Date(q.ts).toLocaleTimeString()}` : "等待推送…"}
                onClick={() => nav(`/quotes/kline?symbol=${encodeURIComponent(key)}`)}
              >
                {DEMO_SYMBOLS[i]}
                <span className="num" style={{ marginLeft: 12, fontWeight: 600 }}>
                  {q ? fmtPrice(q.last) : "—"}
                </span>
              </List.Item>
            );
          })}
        </List>
      </PullToRefresh>
    </div>
  );
}
