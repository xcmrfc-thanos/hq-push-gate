import { type AIQueryResp, type AIScreenSymbol, describeCondition, fmtPrice, fmtVol, joinSymbol } from "@hq/shared";
import { PctText } from "@hq/web-core";
import {
  Button,
  Card,
  Checkbox,
  Popover,
  Select,
  Space,
  Table,
  type TableColumnsType,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import { RESULT_LIMIT_OPTIONS } from "../api/screener";
import { EXTRA_COLUMN_MAP, EXTRA_COLUMNS, type ExtraColumnKey, formatExtraCell } from "../lib/table-columns";

export interface ResultsTableProps {
  result: AIQueryResp;
  market: string;
  limit: number;
  loading: boolean;
  resultHasDaily: boolean;
  visibleExtraKeys: ExtraColumnKey[];
  selectedRowKeys: string[];
  subscribingSymbol: string | undefined;
  onLimitChange: (limit: number) => void;
  onVisibleExtraKeysChange: (keys: ExtraColumnKey[]) => void;
  onSelectedRowKeysChange: (keys: string[]) => void;
  onOpenChart: (symbolKey: string) => void;
  onExportCsv: () => void;
  onAddSelectedToWatchlist: () => void;
  onSubscribe: (symbol: string) => void;
  onOpenSaveRadar: () => void;
  onManageHooks: () => void;
}

/** 选股结果表格卡片：含动态指标列显隐、CSV 导出、批量加自选与单票实时订阅。 */
export function ResultsTable({
  result,
  market,
  limit,
  loading,
  resultHasDaily,
  visibleExtraKeys,
  selectedRowKeys,
  subscribingSymbol,
  onLimitChange,
  onVisibleExtraKeysChange,
  onSelectedRowKeysChange,
  onOpenChart,
  onExportCsv,
  onAddSelectedToWatchlist,
  onSubscribe,
  onOpenSaveRadar,
  onManageHooks,
}: ResultsTableProps) {
  const baseColumns: TableColumnsType<AIScreenSymbol> = [
    {
      title: "标的",
      dataIndex: "symbol",
      render: (v: string, row) => (
        <Space size={6}>
          <Button
            type="link"
            style={{ paddingInline: 0 }}
            onClick={() => onOpenChart(joinSymbol(result.market ?? market, v))}
          >
            {v}
          </Button>
          {row.name && <Typography.Text>{row.name}</Typography.Text>}
          {(row.industry || row.board) && <Tag style={{ marginInlineEnd: 0 }}>{row.industry || row.board}</Tag>}
        </Space>
      ),
    },
    { title: "最新价", dataIndex: "last", render: (v: number) => <span className="num">{fmtPrice(v)}</span> },
    { title: "涨跌幅", dataIndex: "pct", render: (v: number) => <PctText value={v} /> },
    {
      title: "成交额",
      dataIndex: "amount",
      render: (v?: number) => (typeof v === "number" && v > 0 ? `${fmtVol(v)}元` : "—"),
    },
    { title: "成交量", dataIndex: "volume", render: (v: number) => fmtVol(v) },
    {
      title: "命中依据",
      dataIndex: "hit_reason",
      ellipsis: true,
      render: (v?: string) => (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {v || "—"}
        </Typography.Text>
      ),
    },
  ];

  const extraColumns: TableColumnsType<AIScreenSymbol> = visibleExtraKeys.map((key) => {
    const def = EXTRA_COLUMN_MAP[key];
    return {
      title: def.label,
      key,
      dataIndex: def.dataIndex,
      align: "right" as const,
      render: (_v: unknown, row: AIScreenSymbol) => <span className="num">{formatExtraCell(key, row)}</span>,
    };
  });

  const subscribeColumn: TableColumnsType<AIScreenSymbol>[number] = {
    title: "单票实时订阅",
    width: 120,
    render: (_, row) => (
      <Tooltip
        title={resultHasDaily ? "含日频技术指标请使用「保存为策略雷达」全市场监听" : "以此条件为此票创建实时预警"}
      >
        <Button
          size="small"
          type="primary"
          ghost
          disabled={resultHasDaily}
          loading={subscribingSymbol === row.symbol}
          onClick={() => onSubscribe(row.symbol)}
        >
          订阅
        </Button>
      </Tooltip>
    ),
  };

  const columnVisibilityPopover = (
    <Checkbox.Group
      value={visibleExtraKeys}
      onChange={(vals) => onVisibleExtraKeysChange(vals.map(String) as ExtraColumnKey[])}
    >
      <Space orientation="vertical" size={4}>
        {EXTRA_COLUMNS.map((col) => (
          <Checkbox key={col.key} value={col.key}>
            {col.label}
          </Checkbox>
        ))}
      </Space>
    </Checkbox.Group>
  );

  return (
    <Card
      title={`选股结果（${result.symbols.length}）`}
      extra={
        <Space wrap>
          <Tag color="blue" style={{ maxWidth: 420, whiteSpace: "normal", height: "auto" }}>
            {describeCondition(result.condition)}
          </Tag>
          <Space size={4}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              返回条数
            </Typography.Text>
            <Select
              size="small"
              aria-label="返回条数"
              value={limit}
              style={{ width: 76 }}
              options={RESULT_LIMIT_OPTIONS.map((n) => ({ value: n, label: String(n) }))}
              onChange={(v) => onLimitChange(Number(v))}
            />
          </Space>
          <Popover trigger="click" title="列显隐" content={columnVisibilityPopover}>
            <Button size="small">列设置</Button>
          </Popover>
          <Button size="small" onClick={onExportCsv} disabled={result.symbols.length === 0}>
            导出 CSV
          </Button>
          <Button
            size="small"
            type="primary"
            ghost
            disabled={selectedRowKeys.length === 0}
            onClick={onAddSelectedToWatchlist}
          >
            批量加自选{selectedRowKeys.length > 0 ? `（${selectedRowKeys.length}）` : ""}
          </Button>
          <Button size="small" type="primary" ghost onClick={onOpenSaveRadar}>
            保存为策略雷达
          </Button>
          <Button size="small" onClick={onManageHooks}>
            管理雷达/Hooks
          </Button>
        </Space>
      }
    >
      <Table<AIScreenSymbol>
        rowKey="symbol"
        size="small"
        pagination={{ pageSize: 20 }}
        loading={loading}
        dataSource={result.symbols}
        locale={{ emptyText: "没有匹配的标的" }}
        rowSelection={{
          selectedRowKeys,
          onChange: (keys) => onSelectedRowKeysChange(keys.map(String)),
        }}
        scroll={{ x: "max-content" }}
        columns={[...baseColumns, ...extraColumns, subscribeColumn]}
      />
    </Card>
  );
}
