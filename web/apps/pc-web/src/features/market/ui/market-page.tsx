import { fmtVol, MARKET_LABELS, MARKETS, type Market, type QuotePush, splitSymbol } from "@hq/shared";
import { DEFAULT_WATCHLIST_GROUP_ID, errorMessage, useWatchlistStore } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Empty, Input, List, Select, Space, Table, Tabs, Tag, Typography } from "antd";
import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, useQuoteSubscription, useQuotes } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";
import { MARKET_SORT_OPTIONS, type MarketSortKey, quoteAmount, sortMarketRows } from "../lib/market-sort";
import { searchItemKey } from "../lib/watchlist";
import { PriceCell } from "./price-cell";
import { MarketWsBadge } from "./ws-latency-badge";

interface Row {
  key: string;
  code: string;
  market: string;
  quote: QuotePush | undefined;
}

/** 实时行情：统一 watchlistStore 分组自选 + 实时订阅（实时层负责 REST 快照兜底 + 重连恢复，docs/04 §7-3）。 */
export function MarketPage() {
  const nav = useNavigate();
  const [market, setMarket] = useState<Market>("A_SHARE");
  const [keyword, setKeyword] = useState("");
  const [sortKey, setSortKey] = useState<MarketSortKey>("default");
  const [newGroupName, setNewGroupName] = useState("");
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const q = keyword.trim();

  const groups = useWatchlistStore((s) => s.groups);
  const activeGroupId = useWatchlistStore((s) => s.activeGroupId);
  const setActiveGroup = useWatchlistStore((s) => s.setActiveGroup);
  const addSymbols = useWatchlistStore((s) => s.addSymbols);
  const removeSymbols = useWatchlistStore((s) => s.removeSymbols);
  const createGroup = useWatchlistStore((s) => s.createGroup);
  const deleteGroup = useWatchlistStore((s) => s.deleteGroup);

  const activeGroup = groups.find((g) => g.id === activeGroupId) ?? groups[0];
  const symbols = activeGroup?.symbols ?? [];

  useEffect(() => {
    setSelectedKeys((prev) => {
      const next = prev.filter((key) => symbols.includes(key));
      return next.length === prev.length ? prev : next;
    });
  }, [symbols]);

  const search = useQuery({
    queryKey: ["quote", "search", market, q],
    queryFn: () => api.searchQuotes(q, market),
    enabled: q.length > 0,
    staleTime: 10_000,
  });

  useQuoteSubscription(symbols);
  const quotes = useQuotes(symbols);
  const rows = useMemo<Row[]>(
    () =>
      symbols.map((key, i) => {
        const parsed = splitSymbol(key);
        return { key, code: parsed.symbol || key, market: parsed.market, quote: quotes[i] };
      }),
    [symbols, quotes],
  );
  const sortedRows = useMemo(() => sortMarketRows(rows, sortKey), [rows, sortKey]);
  const currentSymbols = useMemo(() => new Set(symbols), [symbols]);
  const results = search.data ?? [];

  const onAddWatch = (key: string) => {
    if (!key || !activeGroup) return;
    addSymbols(activeGroup.id, [key]);
  };

  const onRemoveOne = (key: string) => {
    if (!activeGroup) return;
    removeSymbols(activeGroup.id, [key]);
  };

  const onRemoveSelected = () => {
    if (!activeGroup || selectedKeys.length === 0) return;
    removeSymbols(activeGroup.id, selectedKeys);
    setSelectedKeys([]);
  };

  const onCreateGroup = () => {
    const name = newGroupName.trim();
    if (!name) return;
    createGroup(name);
    setNewGroupName("");
  };

  const onDeleteActiveGroup = () => {
    if (!activeGroup || activeGroup.id === DEFAULT_WATCHLIST_GROUP_ID) return;
    deleteGroup(activeGroup.id);
  };

  return (
    <Card
      title={
        <Space size={10} wrap>
          <span>实时行情</span>
          <MarketWsBadge />
        </Space>
      }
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
                  const added = !!key && currentSymbols.has(key);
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

        <Tabs
          activeKey={activeGroup?.id}
          onChange={setActiveGroup}
          items={groups.map((g) => ({
            key: g.id,
            label: (
              <span>
                {g.name}（{g.symbols.length}）
              </span>
            ),
          }))}
          tabBarExtraContent={
            <Space size={6} wrap>
              <Input
                size="small"
                value={newGroupName}
                onChange={(e) => setNewGroupName(e.target.value)}
                onPressEnter={onCreateGroup}
                placeholder="新分组名称"
                aria-label="新分组名称"
                style={{ width: 140 }}
              />
              <Button size="small" onClick={onCreateGroup} disabled={!newGroupName.trim()}>
                新建分组
              </Button>
              {activeGroup && activeGroup.id !== DEFAULT_WATCHLIST_GROUP_ID && (
                <Button size="small" danger onClick={onDeleteActiveGroup}>
                  删除分组
                </Button>
              )}
            </Space>
          }
        />

        <Space size={10} wrap>
          <Space size={6}>
            <Typography.Text type="secondary">排序</Typography.Text>
            <Select<MarketSortKey>
              value={sortKey}
              onChange={setSortKey}
              style={{ width: 170 }}
              options={[...MARKET_SORT_OPTIONS]}
              aria-label="自选排序"
            />
          </Space>
          <Button danger disabled={selectedKeys.length === 0} onClick={onRemoveSelected}>
            {selectedKeys.length > 0 ? `批量移除（${selectedKeys.length}）` : "批量移除"}
          </Button>
          <Typography.Text type="secondary">共 {symbols.length} 只</Typography.Text>
        </Space>

        <Table<Row>
          size="middle"
          pagination={false}
          rowKey="key"
          dataSource={sortedRows}
          locale={{ emptyText: <Empty description="暂无自选，搜索添加或前往 AI 选股批量加自选" /> }}
          rowSelection={{
            selectedRowKeys: selectedKeys,
            onChange: (keys) => setSelectedKeys(keys.map(String)),
          }}
          columns={[
            {
              title: "市场",
              dataIndex: "market",
              width: 86,
              render: (m: string) => (
                <Tag style={{ marginInlineEnd: 0 }}>{MARKET_LABELS[m as Market] ?? (m || "—")}</Tag>
              ),
            },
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
            {
              title: "成交额",
              render: (_, r) => {
                const amount = quoteAmount(r.quote);
                return amount === undefined ? "—" : fmtVol(amount);
              },
            },
            { title: "成交量", render: (_, r) => (r.quote ? fmtVol(r.quote.vol) : "—") },
            {
              title: "更新时间",
              render: (_, r) => (r.quote ? new Date(r.quote.ts).toLocaleTimeString() : "等待推送"),
            },
            {
              title: "操作",
              width: 80,
              render: (_, r) => (
                <Button size="small" type="link" danger style={{ paddingInline: 0 }} onClick={() => onRemoveOne(r.key)}>
                  移除
                </Button>
              ),
            },
          ]}
        />
      </Space>
    </Card>
  );
}
