import { MARKET_LABELS, MARKETS, type Market, splitSymbol } from "@hq/shared";
import { DEFAULT_WATCHLIST_GROUP_ID, useDebounce, useWatchlistStore } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Empty, Input, Select, Space, Table, type TableColumnsType, Tabs, Tag, Typography } from "antd";
import type { TablePaginationConfig, TableRowSelection } from "antd/es/table/interface";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { api, useQuoteSubscription, useQuotes } from "@/shared/api";
import { MARKET_SORT_OPTIONS, type MarketSortKey, sortMarketRows } from "../lib/market-sort";
import { SymbolAmountCell, SymbolPctCell, SymbolPriceCell, SymbolUpdatedAtCell, SymbolVolumeCell } from "./quote-cells";
import { SymbolSearchPanel } from "./symbol-search-panel";
import { MarketWsBadge } from "./ws-latency-badge";

interface Row {
  key: string;
  code: string;
  market: string;
}

const EMPTY_KEYS: readonly string[] = [];

const MARKET_SELECT_OPTIONS = MARKETS.map((m) => ({ value: m, label: MARKET_LABELS[m] }));

const WATCHLIST_PAGINATION: TablePaginationConfig = {
  pageSize: 50,
  hideOnSinglePage: true,
  showSizeChanger: true,
  pageSizeOptions: ["20", "50", "100"],
  showTotal: (total) => `共 ${total} 只`,
};

/** 实时行情页：统一自选分组与实时订阅，逐单元格细粒度订阅避免整表随 tick 重渲染。 */
export function MarketPage() {
  const nav = useNavigate();
  const [market, setMarket] = useState<Market>("A_SHARE");
  const [keyword, setKeyword] = useState("");
  const [sortKey, setSortKey] = useState<MarketSortKey>("default");
  const [newGroupName, setNewGroupName] = useState("");
  const [selectedKeys, setSelectedKeys] = useState<string[]>([]);
  const debouncedQuery = useDebounce(keyword.trim(), 250);

  const groups = useWatchlistStore((s) => s.groups);
  const activeGroupId = useWatchlistStore((s) => s.activeGroupId);
  const setActiveGroup = useWatchlistStore((s) => s.setActiveGroup);
  const addSymbols = useWatchlistStore((s) => s.addSymbols);
  const removeSymbols = useWatchlistStore((s) => s.removeSymbols);
  const createGroup = useWatchlistStore((s) => s.createGroup);
  const deleteGroup = useWatchlistStore((s) => s.deleteGroup);

  const activeGroup = groups.find((g) => g.id === activeGroupId) ?? groups[0];
  const activeGroupKey = activeGroup?.id;
  const symbols = activeGroup?.symbols ?? EMPTY_KEYS;

  useEffect(() => {
    setSelectedKeys((prev) => {
      const next = prev.filter((key) => symbols.includes(key));
      return next.length === prev.length ? prev : next;
    });
  }, [symbols]);

  const search = useQuery({
    queryKey: ["quote", "search", market, debouncedQuery],
    queryFn: ({ signal }) => api.searchQuotes(debouncedQuery, market, { signal }),
    enabled: debouncedQuery.length > 0,
    staleTime: 10_000,
  });

  useQuoteSubscription(symbols);
  // 默认顺序下不订阅全量 quotes map，仅在启用动态排序时读取批处理快照
  const sortTargets = useMemo(() => (sortKey === "default" ? EMPTY_KEYS : symbols), [sortKey, symbols]);
  const sortQuotes = useQuotes(sortTargets);

  const baseRows = useMemo<Row[]>(
    () =>
      symbols.map((key) => {
        const parsed = splitSymbol(key);
        return { key, code: parsed.symbol || key, market: parsed.market };
      }),
    [symbols],
  );

  const sortedRows = useMemo<Row[]>(() => {
    if (sortKey === "default") return baseRows;
    const sortable = baseRows.map((row, idx) => ({ ...row, quote: sortQuotes[idx] }));
    return sortMarketRows(sortable, sortKey).map(({ key, code, market: m }) => ({ key, code, market: m }));
  }, [baseRows, sortKey, sortQuotes]);

  const currentSymbols = useMemo(() => new Set(symbols), [symbols]);

  const openChart = useCallback((key: string) => nav(`/chart?symbol=${encodeURIComponent(key)}`), [nav]);

  const onAddWatch = useCallback(
    (key: string) => {
      if (!key || !activeGroupKey) return;
      addSymbols(activeGroupKey, [key]);
    },
    [activeGroupKey, addSymbols],
  );

  const onRemoveOne = useCallback(
    (key: string) => {
      if (!activeGroupKey) return;
      removeSymbols(activeGroupKey, [key]);
    },
    [activeGroupKey, removeSymbols],
  );

  const onRemoveSelected = () => {
    if (!activeGroupKey || selectedKeys.length === 0) return;
    removeSymbols(activeGroupKey, selectedKeys);
    setSelectedKeys([]);
  };

  const onCreateGroup = () => {
    const name = newGroupName.trim();
    if (!name) return;
    createGroup(name);
    setNewGroupName("");
  };

  const onDeleteActiveGroup = () => {
    if (!activeGroupKey || activeGroupKey === DEFAULT_WATCHLIST_GROUP_ID) return;
    deleteGroup(activeGroupKey);
  };

  const rowSelection = useMemo<TableRowSelection<Row>>(
    () => ({
      selectedRowKeys: selectedKeys,
      onChange: (keys) => setSelectedKeys(keys.map(String)),
    }),
    [selectedKeys],
  );

  const columns = useMemo<TableColumnsType<Row>>(
    () => [
      {
        title: "市场",
        dataIndex: "market",
        width: 86,
        render: (m: string) => <Tag style={{ marginInlineEnd: 0 }}>{MARKET_LABELS[m as Market] ?? (m || "—")}</Tag>,
      },
      {
        title: "代码",
        dataIndex: "code",
        render: (code: string, r) => (
          <Button type="link" style={{ paddingInline: 0 }} onClick={() => openChart(r.key)}>
            {code}
          </Button>
        ),
      },
      { title: "最新价", key: "last", render: (_, r) => <SymbolPriceCell symbolKey={r.key} /> },
      { title: "涨跌幅", key: "pct", render: (_, r) => <SymbolPctCell symbolKey={r.key} /> },
      { title: "成交额", key: "amount", render: (_, r) => <SymbolAmountCell symbolKey={r.key} /> },
      { title: "成交量", key: "vol", render: (_, r) => <SymbolVolumeCell symbolKey={r.key} /> },
      { title: "更新时间", key: "ts", render: (_, r) => <SymbolUpdatedAtCell symbolKey={r.key} /> },
      {
        title: "操作",
        key: "actions",
        width: 80,
        render: (_, r) => (
          <Button size="small" type="link" danger style={{ paddingInline: 0 }} onClick={() => onRemoveOne(r.key)}>
            移除
          </Button>
        ),
      },
    ],
    [openChart, onRemoveOne],
  );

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
          options={MARKET_SELECT_OPTIONS}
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

        {debouncedQuery.length > 0 && (
          <SymbolSearchPanel
            market={market}
            results={search.data ?? []}
            isPending={search.isPending}
            isError={search.isError}
            error={search.error}
            currentSymbols={currentSymbols}
            onRetry={() => void search.refetch()}
            onAddWatch={onAddWatch}
            onOpenChart={openChart}
          />
        )}

        <Tabs
          activeKey={activeGroupKey}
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
              {activeGroupKey && activeGroupKey !== DEFAULT_WATCHLIST_GROUP_ID && (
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
          pagination={WATCHLIST_PAGINATION}
          scroll={{ x: "max-content", y: 560 }}
          rowKey="key"
          dataSource={sortedRows}
          locale={{ emptyText: <Empty description="暂无自选，搜索添加或前往 AI 选股批量加自选" /> }}
          rowSelection={rowSelection}
          columns={columns}
        />
      </Space>
    </Card>
  );
}
