import { fmtVol, joinSymbol, MARKET_LABELS, MARKETS, type Market, type QuotePush, splitSymbol } from "@hq/shared";
import { errorMessage } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Input, List, Select, Space, Table, Tag, Typography } from "antd";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, useQuoteSubscription, useQuotes } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";
import { addWatchSymbol, createInitialWatchlist, searchItemKey, type Watchlist } from "../lib/watchlist";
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
  const [watchlist, setWatchlist] = useState<Watchlist>(createInitialWatchlist);
  const [keyword, setKeyword] = useState("");
  const q = keyword.trim();

  const search = useQuery({
    queryKey: ["quote", "search", market, q],
    queryFn: () => api.searchQuotes(q, market),
    enabled: q.length > 0,
    staleTime: 10_000,
  });

  const keys = useMemo(() => watchlist[market].map((s) => joinSymbol(market, s)), [market, watchlist]);
  useQuoteSubscription(keys);
  const quotes = useQuotes(keys);
  const rows: Row[] = keys.map((key, i) => ({ key, code: watchlist[market][i] ?? key, quote: quotes[i] }));
  const currentSymbols = useMemo(() => new Set(watchlist[market]), [watchlist, market]);
  const results = search.data ?? [];

  const onAddWatch = (key: string) => {
    if (!key) return;
    setWatchlist((prev) => addWatchSymbol(prev, key));
  };

  return (
    <Card
      title="实时行情"
      extra={
        <Select<Market>
          value={market}
          style={{ width: 120 }}
          onChange={(next) => {
            setMarket(next);
            setKeyword("");
          }}
          options={MARKETS.map((m) => ({ value: m, label: MARKET_LABELS[m] }))}
          aria-label="选择市场"
        />
      }
    >
      <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
        <Input
          allowClear
          value={keyword}
          onChange={(e) => setKeyword(e.target.value)}
          placeholder={`搜索${MARKET_LABELS[market]}代码/名称，添加自选或查看行情`}
          aria-label="搜索标的"
          style={{ maxWidth: 360 }}
        />

        {q.length > 0 && (
          <Card size="small" title={`搜索结果（${results.length}）`}>
            {search.isError ? (
              <Alert
                type="warning"
                showIcon
                title={`搜索失败：${errorMessage(search.error)}`}
                action={
                  <Button size="small" onClick={() => void search.refetch()}>
                    重试
                  </Button>
                }
              />
            ) : search.isPending ? (
              <Typography.Text type="secondary">搜索中…</Typography.Text>
            ) : results.length === 0 ? (
              <Typography.Text type="secondary">未找到匹配标的</Typography.Text>
            ) : (
              <List
                size="small"
                dataSource={results}
                renderItem={(item) => {
                  const key = searchItemKey(item, market);
                  const parsed = splitSymbol(key);
                  const itemMarket = parsed.market as Market;
                  const itemCode = parsed.symbol || item.code || item.symbol;
                  const added = parsed.market === market && currentSymbols.has(itemCode);
                  return (
                    <List.Item
                      actions={[
                        <Button key="add" size="small" disabled={!key || added} onClick={() => onAddWatch(key)}>
                          {added ? "已自选" : "加自选"}
                        </Button>,
                        <Button
                          key="chart"
                          size="small"
                          type="link"
                          disabled={!key}
                          onClick={() => nav(`/chart?symbol=${key}`)}
                        >
                          查看行情
                        </Button>,
                      ]}
                    >
                      <Space size={8} wrap>
                        <Typography.Text strong>{itemCode || "—"}</Typography.Text>
                        {item.name && <Typography.Text>{item.name}</Typography.Text>}
                        <Tag style={{ marginInlineEnd: 0 }}>
                          {MARKET_LABELS[itemMarket] ?? (parsed.market || market)}
                        </Tag>
                      </Space>
                    </List.Item>
                  );
                }}
              />
            )}
          </Card>
        )}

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
      </Space>
    </Card>
  );
}
