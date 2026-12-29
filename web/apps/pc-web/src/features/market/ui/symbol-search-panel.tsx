import { MARKET_LABELS, type Market, normalizeSymbolKey, type QuoteSearchItem, splitSymbol } from "@hq/shared";
import { errorMessage } from "@hq/web-core";
import { Alert, Button, Card, List, Space, Tag, Typography } from "antd";

export interface SymbolSearchPanelProps {
  market: Market;
  results: readonly QuoteSearchItem[];
  isPending: boolean;
  isError: boolean;
  error: unknown;
  currentSymbols: ReadonlySet<string>;
  onRetry: () => void;
  onAddWatch: (key: string) => void;
  onOpenChart: (key: string) => void;
}

/** 标的模糊搜索结果卡片：支持一键加入当前自选分组或直达 K 线页。 */
export function SymbolSearchPanel({
  market,
  results,
  isPending,
  isError,
  error,
  currentSymbols,
  onRetry,
  onAddWatch,
  onOpenChart,
}: SymbolSearchPanelProps) {
  return (
    <Card size="small" title={`搜索结果（${results.length}）`}>
      {isError ? (
        <Alert
          type="warning"
          showIcon
          title={`搜索失败：${errorMessage(error)}`}
          action={
            <Button size="small" onClick={onRetry}>
              重试
            </Button>
          }
        />
      ) : isPending ? (
        <Typography.Text type="secondary">搜索中…</Typography.Text>
      ) : results.length === 0 ? (
        <Typography.Text type="secondary">未找到匹配标的</Typography.Text>
      ) : (
        <List
          size="small"
          dataSource={[...results]}
          renderItem={(item) => {
            const key = normalizeSymbolKey(item.symbol || item.code || "", item.market || market);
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
                  <Button key="chart" size="small" type="link" disabled={!key} onClick={() => onOpenChart(key)}>
                    查看行情
                  </Button>,
                ]}
              >
                <Space size={8} wrap>
                  <Typography.Text strong>{itemCode || "—"}</Typography.Text>
                  {item.name && <Typography.Text>{item.name}</Typography.Text>}
                  <Tag style={{ marginInlineEnd: 0 }}>{MARKET_LABELS[itemMarket] ?? (parsed.market || market)}</Tag>
                </Space>
              </List.Item>
            );
          }}
        />
      )}
    </Card>
  );
}
