import {
  type AIQueryResp,
  type AIScreenSymbol,
  describeCondition,
  fmtPrice,
  fmtVol,
  joinSymbol,
  SCORE_DISCLAIMER,
  type ScoreWeights,
} from "@hq/shared";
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
import { type Key, useMemo } from "react";
import { RESULT_LIMIT_OPTIONS } from "../api/screener";
import { rowWeightedScore, SCREENER_BEHAVIOR_NOTE } from "../lib/score-ranking";
import { EXTRA_COLUMN_MAP, EXTRA_COLUMNS, type ExtraColumnKey, formatExtraCell } from "../lib/table-columns";
import { ScoreDetailPopover, ScoreWeightsBar } from "./score-weights-bar";

export interface ResultsTableProps {
  result: AIQueryResp;
  symbols: readonly AIScreenSymbol[];
  market: string;
  limit: number;
  loading: boolean;
  resultHasDaily: boolean;
  scoreWeights: ScoreWeights;
  customScoreWeights: boolean;
  visibleExtraKeys: ExtraColumnKey[];
  selectedRowKeys: string[];
  subscribingSymbol: string | undefined;
  onLimitChange: (limit: number) => void;
  onScoreWeightsChange: (weights: ScoreWeights) => void;
  onResetScoreWeights: () => void;
  onVisibleExtraKeysChange: (keys: ExtraColumnKey[]) => void;
  onSelectedRowKeysChange: (keys: string[]) => void;
  onOpenChart: (symbolKey: string) => void;
  onExportCsv: () => void;
  onAddSelectedToWatchlist: () => void;
  onSubscribe: (symbol: string) => void;
  onOpenSaveRadar: () => void;
  onManageHooks: () => void;
}

function fmtDimScore(v: number | null | undefined): string {
  return typeof v === "number" && Number.isFinite(v) ? v.toFixed(1) : "—";
}

/** 选股结果表格卡片：含四维客观参考分与权重调节、动态指标列显隐、CSV 导出与单票订阅。 */
export function ResultsTable({
  result,
  symbols,
  market,
  limit,
  loading,
  resultHasDaily,
  scoreWeights,
  customScoreWeights,
  visibleExtraKeys,
  selectedRowKeys,
  subscribingSymbol,
  onLimitChange,
  onScoreWeightsChange,
  onResetScoreWeights,
  onVisibleExtraKeysChange,
  onSelectedRowKeysChange,
  onOpenChart,
  onExportCsv,
  onAddSelectedToWatchlist,
  onSubscribe,
  onOpenSaveRadar,
  onManageHooks,
}: ResultsTableProps) {
  const resultMarket = result.market ?? market;

  const columns = useMemo<TableColumnsType<AIScreenSymbol>>(() => {
    const baseColumns: TableColumnsType<AIScreenSymbol> = [
      {
        title: "标的",
        dataIndex: "symbol",
        render: (v: string, row) => (
          <Space size={6}>
            <Button type="link" style={{ paddingInline: 0 }} onClick={() => onOpenChart(joinSymbol(resultMarket, v))}>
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
        title: "综合参考分",
        key: "weighted_score",
        align: "right",
        render: (_, row) => {
          const score = rowWeightedScore(row, scoreWeights);
          return (
            <Popover
              trigger="click"
              title="四维客观因子明细"
              content={
                <ScoreDetailPopover
                  row={row}
                  weights={scoreWeights}
                  onOpenChart={() => onOpenChart(joinSymbol(resultMarket, row.symbol))}
                />
              }
            >
              <Button size="small" type="link" style={{ paddingInline: 0 }} aria-label={`${row.symbol}四维因子明细`}>
                <span className="num">{score !== undefined ? score.toFixed(2) : "—"}</span>
              </Button>
            </Popover>
          );
        },
      },
      {
        title: "基本面",
        dataIndex: "score_fundamental",
        align: "right",
        render: (v?: number | null) => <span className="num">{fmtDimScore(v)}</span>,
      },
      {
        title: "资金面",
        dataIndex: "score_capital",
        align: "right",
        render: (v?: number | null) => <span className="num">{fmtDimScore(v)}</span>,
      },
      {
        title: "消息面",
        dataIndex: "score_news",
        align: "right",
        render: (v?: number | null) => <span className="num">{fmtDimScore(v)}</span>,
      },
      {
        title: <Tooltip title={SCREENER_BEHAVIOR_NOTE}>历史股性</Tooltip>,
        dataIndex: "score_behavior",
        align: "right",
        render: (v?: number | null) => <span className="num">{fmtDimScore(v)}</span>,
      },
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

    return [...baseColumns, ...extraColumns, subscribeColumn];
  }, [onOpenChart, onSubscribe, resultHasDaily, resultMarket, scoreWeights, subscribingSymbol, visibleExtraKeys]);

  const rowSelection = useMemo(
    () => ({
      selectedRowKeys,
      onChange: (keys: readonly Key[]) => onSelectedRowKeysChange(keys.map(String)),
    }),
    [onSelectedRowKeysChange, selectedRowKeys],
  );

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
      title={`选股结果（${symbols.length}）`}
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
          <Button size="small" onClick={onExportCsv} disabled={symbols.length === 0}>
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
      <ScoreWeightsBar
        weights={scoreWeights}
        customActive={customScoreWeights}
        onChange={onScoreWeightsChange}
        onReset={onResetScoreWeights}
      />

      <Table<AIScreenSymbol>
        rowKey="symbol"
        size="small"
        pagination={{ pageSize: 20 }}
        loading={loading}
        dataSource={[...symbols]}
        locale={{ emptyText: "没有匹配的标的" }}
        rowSelection={rowSelection}
        scroll={{ x: "max-content" }}
        columns={columns}
      />

      <Typography.Text type="secondary" style={{ display: "block", marginTop: 10, fontSize: 12 }}>
        {SCORE_DISCLAIMER}
      </Typography.Text>
    </Card>
  );
}
