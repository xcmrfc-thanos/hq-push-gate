import {
  type AIQueryResp,
  type AIScreenSymbol,
  type CondNode,
  conditionToRuleInput,
  describeCondition,
  fmtPrice,
  fmtVol,
  hasDailyIndicator,
  isUnknownCondition,
  joinSymbol,
  MARKETS,
  marketLabel,
  type ScreenFilters,
  validateCondition,
} from "@hq/shared";
import { watchlistStore } from "@hq/web-core";
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Form,
  Input,
  Modal,
  Popover,
  Select,
  Space,
  Statistic,
  Switch,
  Table,
  type TableColumnsType,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import { useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useCreateRadar, useHookEndpoints } from "@/features/hooks";
import { useCreateRule } from "@/features/rules";
import { describeScreenFilters } from "@/shared/lib/screen-filters";
import { useNotify } from "@/shared/ui/notify";
import { PctText } from "@/shared/ui/pct-text";
import {
  RESULT_LIMIT,
  RESULT_LIMIT_OPTIONS,
  useAIChat,
  useAIMeta,
  useFrequencyPreview,
  useScreen,
} from "../api/screener";
import { type ChatBubble, type ChatSnapshot, compactSummary, describeAssistantReply } from "../lib/chat";
import { downloadCsv } from "../lib/csv-export";
import { assessFrequency } from "../lib/frequency";
import { filterEnabledEndpoints, tradingHoursHint } from "../lib/radar";
import {
  autoVisibleColumnKeys,
  buildScreenerCsv,
  EXTRA_COLUMN_MAP,
  EXTRA_COLUMNS,
  type ExtraColumnKey,
  formatExtraCell,
} from "../lib/table-columns";
import { ConditionBuilder } from "./condition-builder";
import { FilterPanel } from "./filter-panel";
import { type ScreenerTemplatePayload, TemplateGallery } from "./template-gallery";

const FALLBACK_SORT_OPTIONS = [
  { value: "pct_desc", label: "涨幅由高到低" },
  { value: "pct_asc", label: "跌幅由深到浅" },
  { value: "amount_desc", label: "成交额由高到低" },
  { value: "volume_desc", label: "成交量由高到低" },
  { value: "last_desc", label: "股价由高到低" },
  { value: "last_asc", label: "股价由低到高" },
];

const QUICK_PROMPTS = [
  "涨幅超过3%且成交额大于1亿",
  "排除ST，只要主板",
  "叠加均线多头排列",
  "叠加MACD金叉并按成交额排序",
  "连涨3天且创20日新高",
];

interface ExplainNotice {
  mode: string;
  text: string;
}

interface RadarDraftForm {
  name: string;
  intervalSec: number;
  channelPrefer: string;
  endpointIds?: string[];
  tradingHoursOnly?: boolean;
}

/** 选股工作台（docs/14 P2-4 + P2-14）：可视化筛选栏 + 模板/收藏 + 多轮气泡对话与撤回
 * + 动态列/列显隐/CSV/批量自选 + 保存雷达内嵌 30 天命中频次预览。 */
export function ScreenerPage() {
  const nav = useNavigate();
  const notify = useNotify();
  const meta = useAIMeta();
  const screen = useScreen();
  const chat = useAIChat();
  const createRule = useCreateRule();
  const createRadar = useCreateRadar();
  const hookEndpoints = useHookEndpoints();

  const [cond, setCond] = useState<CondNode | null>(null);
  const [filters, setFilters] = useState<ScreenFilters>({});
  const [market, setMarket] = useState("A_SHARE");
  const [sortBy, setSortBy] = useState("pct_desc");
  const [limit, setLimit] = useState<number>(RESULT_LIMIT);
  const [nl, setNl] = useState("");
  const [bubbles, setBubbles] = useState<ChatBubble[]>([]);
  const [snapshots, setSnapshots] = useState<ChatSnapshot[]>([]);
  const [explain, setExplain] = useState<ExplainNotice | null>(null);
  const [result, setResult] = useState<AIQueryResp | null>(null);
  const [visibleExtraKeys, setVisibleExtraKeys] = useState<ExtraColumnKey[]>([]);
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [radarOpen, setRadarOpen] = useState(false);
  const [radarForm] = Form.useForm<RadarDraftForm>();
  const bubbleSeq = useRef(0);
  const enabledEndpoints = filterEnabledEndpoints(hookEndpoints.data);
  const frequency = useFrequencyPreview(cond, filters, market, radarOpen && cond !== null);
  const freqAssessment = frequency.data ? assessFrequency(frequency.data) : null;

  const errs = cond && meta.data ? validateCondition(cond, meta.data) : [];
  const sortOptions = meta.data?.sort_options ?? FALLBACK_SORT_OPTIONS;
  const resultHasDaily = result ? hasDailyIndicator(result.condition) : false;

  const nextBubbleId = () => {
    bubbleSeq.current += 1;
    return bubbleSeq.current;
  };

  const applyResult = (r: AIQueryResp, requestedFilters: ScreenFilters) => {
    setResult(r);
    setVisibleExtraKeys(autoVisibleColumnKeys(r.condition, r.filters ?? requestedFilters));
    setSelectedRowKeys([]);
  };

  const runScreen = (
    node: CondNode | null,
    nextSort = sortBy,
    nextMarket = market,
    nextFilters = filters,
    nextLimit = limit,
  ) => {
    if (!node) return notify.warning("先添加至少一个条件");
    if (!meta.data) return;
    const problems = validateCondition(node, meta.data);
    if (problems.length > 0) return notify.warning(problems[0] ?? "条件不完整");
    setExplain(null);
    screen.mutate(
      { condition: node, filters: nextFilters, market: nextMarket, sortBy: nextSort, limit: nextLimit },
      {
        onSuccess: (r) => applyResult(r, nextFilters),
        onError: (e) => notify.error(e),
      },
    );
  };

  const sendChat = (inputText?: string) => {
    if (chat.isPending) return;
    const q = (inputText ?? nl).trim();
    if (!q) return notify.warning("输入选股要求或追问，如「去掉ST」「按成交额排」");
    const snapshot: ChatSnapshot = { cond, filters, sortBy, result, bubbles };
    setBubbles((prev) => [...prev, { id: nextBubbleId(), role: "user", text: q }]);
    chat.mutate(
      {
        q,
        prevCondition: cond,
        prevFilters: filters,
        prevSortBy: sortBy,
        prevSummary: compactSummary(result?.summary),
        market,
        limit,
      },
      {
        onSuccess: (r) => {
          if (isUnknownCondition(r.condition)) {
            const mode = String(r.condition.mode ?? "unsupported");
            const fallback =
              mode === "off_topic"
                ? "该问题与股票行情筛选无关，试试输入：涨幅大于3%且均线多头"
                : "暂不支持该类条件，目前支持量价、涨跌幅、技术指标（均线/MACD/RSI/新高/连涨）与板块/ST 过滤";
            const text = r.explain || fallback;
            setExplain({ mode, text });
            setBubbles((prev) => [...prev, { id: nextBubbleId(), role: "assistant", text }]);
            setSnapshots((prev) => [...prev.slice(-19), snapshot]);
            return;
          }
          setExplain(null);
          setCond(r.condition);
          setFilters(r.filters ?? {});
          if (r.sort_by) setSortBy(r.sort_by);
          applyResult(r, r.filters ?? {});
          setBubbles((prev) => [...prev, { id: nextBubbleId(), role: "assistant", text: describeAssistantReply(r) }]);
          setSnapshots((prev) => [...prev.slice(-19), snapshot]);
          setNl("");
          if (r.changes) notify.success(r.changes);
        },
        onError: (e) => {
          setBubbles(snapshot.bubbles);
          notify.error(e);
        },
      },
    );
  };

  const undoChat = () => {
    const last = snapshots[snapshots.length - 1];
    if (!last) return;
    setSnapshots((prev) => prev.slice(0, -1));
    setCond(last.cond);
    setFilters(last.filters);
    setSortBy(last.sortBy);
    setResult(last.result);
    setBubbles(last.bubbles);
    setSelectedRowKeys([]);
    setExplain(null);
    setNl("");
    setVisibleExtraKeys(
      last.result ? autoVisibleColumnKeys(last.result.condition, last.result.filters ?? last.filters) : [],
    );
    notify.success("已撤回上一轮对话");
  };

  const resetChat = () => {
    setCond(null);
    setFilters({});
    setBubbles([]);
    setSnapshots([]);
    setExplain(null);
    setResult(null);
    setNl("");
    setVisibleExtraKeys([]);
    setSelectedRowKeys([]);
  };

  const removeFilterKey = (key: keyof ScreenFilters) => {
    const next = { ...filters };
    delete next[key];
    setFilters(next);
    if (cond) runScreen(cond, sortBy, market, next);
  };

  const applyTemplate = (payload: ScreenerTemplatePayload) => {
    const nextCondition = JSON.parse(JSON.stringify(payload.condition)) as CondNode;
    const nextFilters: ScreenFilters = payload.filters ? { ...payload.filters } : {};
    const nextSort = payload.sortBy || sortBy;
    setCond(nextCondition);
    setFilters(nextFilters);
    if (payload.sortBy) setSortBy(payload.sortBy);
    setSnapshots([]);
    setBubbles([]);
    if (!meta.data) return;
    const problems = validateCondition(nextCondition, meta.data);
    if (problems.length > 0) return notify.warning(problems[0] ?? "模板条件不完整");
    runScreen(nextCondition, nextSort, market, nextFilters);
  };

  const changeLimit = (nextLimit: number) => {
    setLimit(nextLimit);
    if (cond && result) runScreen(cond, sortBy, market, filters, nextLimit);
  };

  const exportCsv = () => {
    if (!result) return;
    downloadCsv(`ai-screener-${result.market ?? market}.csv`, buildScreenerCsv(result.symbols, visibleExtraKeys));
    notify.success(`已导出 ${result.symbols.length} 条 CSV`);
  };

  const addSelectedToWatchlist = () => {
    if (!result || selectedRowKeys.length === 0) return;
    const selected = new Set(selectedRowKeys);
    const state = watchlistStore.getState();
    const targetGroup = state.groups.find((g) => g.id === state.activeGroupId) ?? state.groups[0];
    if (!targetGroup) return notify.warning("暂无可用自选分组");
    const keys = result.symbols
      .filter((s) => selected.has(s.symbol))
      .map((s) => joinSymbol(result.market ?? market, s.symbol));
    watchlistStore.getState().addSymbols(targetGroup.id, keys);
    setSelectedRowKeys([]);
    notify.success(`已添加 ${keys.length} 只标的到自选分组「${targetGroup.name}」`);
  };

  const subscribe = (symbol: string) => {
    if (!result) return;
    const mapped = conditionToRuleInput(result.condition, result.market ?? market, symbol);
    if (!mapped.ok) return notify.warning(mapped.reason);
    createRule.mutate(mapped.rule, {
      onSuccess: () => notify.success(`${symbol} 预警规则已创建（经 outbox 广播到 Flink）`),
      onError: (e) => notify.error(e),
    });
  };

  const openSaveRadar = () => {
    if (!result || !cond) return;
    radarForm.setFieldsValue({
      name: describeCondition(cond).slice(0, 28) || "AI 选股雷达",
      intervalSec: 60,
      channelPrefer: "webhook",
      endpointIds: [],
      tradingHoursOnly: market !== "CRYPTO",
    });
    setRadarOpen(true);
  };

  const onSaveRadar = (v: RadarDraftForm) => {
    if (!cond || !meta.data) return notify.warning("先添加至少一个条件");
    const problems = validateCondition(cond, meta.data);
    if (problems.length > 0) return notify.warning(problems[0] ?? "条件不完整");
    createRadar.mutate(
      {
        name: v.name,
        market,
        condition: cond,
        filters: Object.keys(filters).length > 0 ? filters : undefined,
        sortBy,
        intervalSec: v.intervalSec,
        channelPrefer: v.channelPrefer,
        endpointIds: v.endpointIds?.length ? v.endpointIds : undefined,
        tradingHoursOnly: v.tradingHoursOnly,
      },
      {
        onSuccess: () => {
          setRadarOpen(false);
          notify.success("策略雷达已保存，可在「Hooks 雷达」页一键试跑或查看推送日志");
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const activeFilterEntries = describeScreenFilters(filters);

  const baseColumns: TableColumnsType<AIScreenSymbol> = [
    {
      title: "标的",
      dataIndex: "symbol",
      render: (v: string, row) => (
        <Space size={6}>
          <Button
            type="link"
            style={{ paddingInline: 0 }}
            onClick={() => nav(`/chart?symbol=${joinSymbol(result?.market ?? market, v)}`)}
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
        title={
          resultHasDaily ? "含日频技术指标请使用「保存为策略雷达」全市场监听" : "以此条件为此票创建 Flink 实时预警"
        }
      >
        <Button
          size="small"
          type="primary"
          ghost
          disabled={resultHasDaily}
          loading={createRule.isPending && createRule.variables?.symbol === row.symbol}
          onClick={() => subscribe(row.symbol)}
        >
          订阅
        </Button>
      </Tooltip>
    ),
  };

  const columnVisibilityPopover = (
    <Checkbox.Group
      value={visibleExtraKeys}
      onChange={(vals) => setVisibleExtraKeys(vals.map(String) as ExtraColumnKey[])}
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
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card
        title="AI 对话选股工作台"
        extra={
          <Space size={10} wrap>
            <Space size={6}>
              <Typography.Text type="secondary">市场</Typography.Text>
              <Select
                value={market}
                onChange={(m) => {
                  setMarket(m);
                  if (cond && result) runScreen(cond, sortBy, m);
                }}
                style={{ width: 100 }}
                options={MARKETS.map((m) => ({ value: m, label: marketLabel(m) }))}
                aria-label="筛选市场"
              />
            </Space>
            <Space size={6}>
              <Typography.Text type="secondary">排序</Typography.Text>
              <Select
                value={sortBy}
                onChange={(s) => {
                  setSortBy(s);
                  if (cond && result) runScreen(cond, s, market);
                }}
                style={{ width: 145 }}
                options={sortOptions}
                aria-label="结果排序"
              />
            </Space>
            {(bubbles.length > 0 || snapshots.length > 0) && (
              <Button size="small" disabled={snapshots.length === 0 || chat.isPending} onClick={undoChat}>
                撤回上一轮
              </Button>
            )}
            {(bubbles.length > 0 || cond) && (
              <Button size="small" onClick={resetChat}>
                新对话
              </Button>
            )}
          </Space>
        }
      >
        {meta.isError && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            title="白名单元数据加载失败"
            action={
              <Button size="small" onClick={() => void meta.refetch()}>
                重试
              </Button>
            }
          />
        )}

        <Space.Compact style={{ width: "100%", marginBottom: 8 }}>
          <Input
            placeholder={
              cond
                ? "多轮追问：如「去掉ST」「仅看主板」「叠加MACD金叉」「按成交额排」"
                : "AI 选股 / 问答：如「涨幅超过3%且均线多头」或「什么是量比」"
            }
            value={nl}
            onChange={(e) => setNl(e.target.value)}
            onPressEnter={() => sendChat()}
            maxLength={500}
          />
          <Button type="primary" loading={chat.isPending} disabled={chat.isPending} onClick={() => sendChat()}>
            {cond ? "追问调整" : "AI 选股"}
          </Button>
        </Space.Compact>

        <Space size={6} wrap style={{ marginBottom: 10 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            快捷试问：
          </Typography.Text>
          {QUICK_PROMPTS.map((p) => (
            <Tag
              key={p}
              aria-disabled={chat.isPending}
              style={{
                cursor: chat.isPending ? "not-allowed" : "pointer",
                opacity: chat.isPending ? 0.5 : 1,
                marginInlineEnd: 0,
              }}
              onClick={chat.isPending ? undefined : () => sendChat(p)}
            >
              {p}
            </Tag>
          ))}
        </Space>

        {bubbles.length > 0 && (
          <div data-testid="chat-history" style={{ marginBottom: 10, maxHeight: 240, overflowY: "auto" }}>
            {bubbles.map((b) => (
              <div
                key={b.id}
                className={`chat-bubble chat-bubble-${b.role}`}
                data-role={b.role}
                style={{
                  display: "flex",
                  justifyContent: b.role === "user" ? "flex-end" : "flex-start",
                  marginBottom: 6,
                }}
              >
                <div
                  style={{
                    maxWidth: "82%",
                    padding: "6px 10px",
                    borderRadius: 8,
                    whiteSpace: "pre-wrap",
                    fontSize: 13,
                    background: b.role === "user" ? "#e6f4ff" : "#f6ffed",
                    border: `1px solid ${b.role === "user" ? "#91caff" : "#b7eb8f"}`,
                  }}
                >
                  <Typography.Text strong style={{ fontSize: 11, display: "block" }}>
                    {b.role === "user" ? "你" : "AI"}
                  </Typography.Text>
                  <div>{b.text}</div>
                </div>
              </div>
            ))}
          </div>
        )}

        {activeFilterEntries.length > 0 && (
          <div style={{ marginBottom: 10 }}>
            <Space size={6} wrap>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                已叠加过滤：
              </Typography.Text>
              {activeFilterEntries.map((item) => (
                <Tag
                  key={item.key}
                  color="purple"
                  closable
                  onClose={() => removeFilterKey(item.key)}
                  style={{ marginInlineEnd: 0 }}
                >
                  {item.label}
                </Tag>
              ))}
            </Space>
          </div>
        )}

        {explain && (
          <Alert
            type={explain.mode === "explain" ? "info" : "warning"}
            showIcon
            closable
            onClose={() => setExplain(null)}
            style={{ marginBottom: 12 }}
            title={
              explain.mode === "explain"
                ? "AI 概念解释"
                : explain.mode === "off_topic"
                  ? "未识别为行情筛选问题"
                  : "暂不支持的条件维度"
            }
            description={explain.text}
          />
        )}

        {meta.data ? (
          <ConditionBuilder meta={meta.data} value={cond} onChange={setCond} onClear={() => setCond(null)} />
        ) : (
          !meta.isError && <Typography.Text type="secondary">条件块加载中…</Typography.Text>
        )}

        <TemplateGallery current={cond ? { condition: cond, filters, sortBy } : null} onApply={applyTemplate} />

        <FilterPanel value={filters} onChange={setFilters} />

        <Space style={{ marginTop: 12 }} wrap>
          <Button type="primary" loading={screen.isPending} onClick={() => runScreen(cond)}>
            立即选股
          </Button>
          {result && (
            <Button type="default" onClick={openSaveRadar}>
              保存为策略雷达（全市场 Hook）
            </Button>
          )}
          {errs.length > 0 && <Typography.Text type="danger">{errs[0]}</Typography.Text>}
        </Space>
      </Card>

      {result?.summary && (
        <Card size="small" title="盘面客观汇总">
          <Space size={28} wrap style={{ marginBottom: 10 }}>
            <Statistic title="命中标的" value={result.summary.total} suffix="只" />
            <Statistic
              title="平均涨跌幅"
              value={result.summary.avg_pct}
              precision={2}
              suffix="%"
              styles={{ content: { color: result.summary.avg_pct >= 0 ? "#cf1322" : "#3f8600" } }}
            />
            <Statistic title="涨 / 跌" value={`${result.summary.up_count} / ${result.summary.down_count}`} />
            {result.summary.total_amount > 0 && (
              <Statistic title="累计成交额" value={`${fmtVol(result.summary.total_amount)}元`} />
            )}
          </Space>
          <Space orientation="vertical" size={4} style={{ width: "100%" }}>
            {result.summary.highlights.map((h) => (
              <Typography.Text key={h} style={{ fontSize: 13 }}>
                • {h}
              </Typography.Text>
            ))}
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {result.summary.disclaimer}
            </Typography.Text>
          </Space>
        </Card>
      )}

      {result && (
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
                  onChange={(v) => changeLimit(Number(v))}
                />
              </Space>
              <Popover trigger="click" title="列显隐" content={columnVisibilityPopover}>
                <Button size="small">列设置</Button>
              </Popover>
              <Button size="small" onClick={exportCsv} disabled={result.symbols.length === 0}>
                导出 CSV
              </Button>
              <Button
                size="small"
                type="primary"
                ghost
                disabled={selectedRowKeys.length === 0}
                onClick={addSelectedToWatchlist}
              >
                批量加自选{selectedRowKeys.length > 0 ? `（${selectedRowKeys.length}）` : ""}
              </Button>
              <Button size="small" type="primary" ghost onClick={openSaveRadar}>
                保存为策略雷达
              </Button>
              <Button size="small" onClick={() => nav("/hooks")}>
                管理雷达/Hooks
              </Button>
            </Space>
          }
        >
          <Table<AIScreenSymbol>
            rowKey="symbol"
            size="small"
            pagination={{ pageSize: 20 }}
            loading={screen.isPending || chat.isPending}
            dataSource={result.symbols}
            locale={{ emptyText: "没有匹配的标的" }}
            rowSelection={{
              selectedRowKeys,
              onChange: (keys) => setSelectedRowKeys(keys.map(String)),
            }}
            scroll={{ x: "max-content" }}
            columns={[...baseColumns, ...extraColumns, subscribeColumn]}
          />
        </Card>
      )}

      <Modal
        title="保存为策略雷达（动态选股池 Hook）"
        open={radarOpen}
        onCancel={() => setRadarOpen(false)}
        onOk={() => radarForm.submit()}
        confirmLoading={createRadar.isPending}
      >
        {radarOpen && (
          <div style={{ marginBottom: 12 }}>
            {frequency.isLoading ? (
              <Alert type="info" showIcon title="正在统计近 30 天命中频次…" />
            ) : frequency.isError ? (
              <Alert type="warning" showIcon title="命中频次预览暂不可用（不影响保存雷达）" />
            ) : frequency.data && freqAssessment ? (
              <Space orientation="vertical" size={6} style={{ width: "100%" }}>
                <Alert
                  type={freqAssessment.level === "warning" ? "warning" : "info"}
                  showIcon
                  title={freqAssessment.title}
                  description={freqAssessment.detail}
                />
                <Space size={20} wrap>
                  <Statistic title="日均命中" value={frequency.data.avg_daily} precision={1} suffix="只" />
                  <Statistic title="峰值" value={frequency.data.max_daily} suffix="只" />
                  <Statistic title="最低" value={frequency.data.min_daily} suffix="只" />
                </Space>
                {frequency.data.recent.length > 0 && (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    最近 {frequency.data.recent.length} 天：
                    {frequency.data.recent
                      .slice(-7)
                      .map((p) => `${p.date} ${p.hits}只`)
                      .join(" / ")}
                  </Typography.Text>
                )}
              </Space>
            ) : null}
          </div>
        )}
        <Form<RadarDraftForm> form={radarForm} layout="vertical" onFinish={onSaveRadar}>
          <Form.Item name="name" label="雷达名称" rules={[{ required: true, message: "请输入雷达名称" }]}>
            <Input maxLength={64} placeholder="如：主板均线多头放量雷达" />
          </Form.Item>
          <Form.Item name="intervalSec" label="全市场扫描间隔" rules={[{ required: true }]}>
            <Select
              options={[
                { value: 30, label: "每 30 秒" },
                { value: 60, label: "每 1 分钟" },
                { value: 300, label: "每 5 分钟" },
                { value: 1800, label: "每 30 分钟" },
              ]}
            />
          </Form.Item>
          <Form.Item name="channelPrefer" label="默认兜底通道" rules={[{ required: true }]}>
            <Select
              options={[
                { value: "webhook", label: "开发者 Webhook（HMAC v2 签名 JSON）" },
                { value: "feishu", label: "飞书群机器人" },
                { value: "dd", label: "钉钉群机器人" },
                { value: "email", label: "邮件" },
              ]}
            />
          </Form.Item>
          {enabledEndpoints.length > 0 && (
            <Form.Item name="endpointIds" label="绑定自定义多端点（可选，优先于默认通道）">
              <Select
                mode="multiple"
                allowClear
                placeholder="选择一个或多个自定义 Hook 端点"
                options={enabledEndpoints.map((ep) => ({
                  value: ep.id,
                  label: `${ep.name} (${ep.endpointType})`,
                }))}
              />
            </Form.Item>
          )}
          <Form.Item name="tradingHoursOnly" label={tradingHoursHint(market)} valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
}
