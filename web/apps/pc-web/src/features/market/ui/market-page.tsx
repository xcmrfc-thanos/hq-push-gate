import { DEMO_SYMBOLS, fmtVol, joinSymbol, MARKET_LABELS, MARKETS, type Market, type QuotePush } from "@hq/shared";
import { Button, Card, Select, Table } from "antd";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useQuoteSubscription, useQuotes } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";
import { PriceCell } from "./price-cell";

interface Row {
  key: string;
  code: string;
  quote: QuotePush | undefined;
}

/** 实时行情：进入即订阅（实时层负责 REST 快照兜底 + 重连恢复，docs/04 §7-3）。 */
export function MarketPage() {
  const nav = useNavigate();
  const [market, setMarket] = useState<Market>("A_SHARE");
  const keys = useMemo(() => DEMO_SYMBOLS.map((s) => joinSymbol(market, s)), [market]);
  useQuoteSubscription(keys);
  const quotes = useQuotes(keys);
  const rows: Row[] = keys.map((key, i) => ({ key, code: DEMO_SYMBOLS[i] ?? key, quote: quotes[i] }));

  return (
    <Card
      title="实时行情"
      extra={
        <Select<Market>
          value={market}
          style={{ width: 120 }}
          onChange={setMarket}
          options={MARKETS.map((m) => ({ value: m, label: MARKET_LABELS[m] }))}
          aria-label="选择市场"
        />
      }
    >
      <Table<Row>
        size="middle"
        pagination={false}
        dataSource={rows}
        columns={[
          {
            title: "代码",
            dataIndex: "code",
            render: (code: string, r) => (
              <Button type="link" style={{ paddingInline: 0 }} onClick={() => nav(`/chart?symbol=${r.key}`)}>
                {code}
              </Button>
            ),
          },
          { title: "最新价", render: (_, r) => <PriceCell value={r.quote?.last} /> },
          { title: "涨跌幅", render: (_, r) => <PctText value={r.quote?.pct} /> },
          { title: "成交量", render: (_, r) => (r.quote ? fmtVol(r.quote.vol) : "—") },
          {
            title: "更新时间",
            render: (_, r) => (r.quote ? new Date(r.quote.ts).toLocaleTimeString() : "等待推送"),
          },
        ]}
      />
    </Card>
  );
}
