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
import {
  Alert,
  Button,
  Card,
  Form,
  Input,
  Modal,
  Select,
  Space,
  Statistic,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
} from "antd";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useCreateRadar, useHookEndpoints } from "@/features/hooks";
import { useCreateRule } from "@/features/rules";
import { useNotify } from "@/shared/ui/notify";
import { PctText } from "@/shared/ui/pct-text";
import { useAIChat, useAIMeta, useScreen } from "../api/screener";
import { ConditionBuilder } from "./condition-builder";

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

const BOARD_LABELS: Record<string, string> = {
  MAIN: "主板",
  CHINEXT: "创业板",
  STAR: "科创板",
  BSE: "北交所",
};

interface ExplainNotice {
  mode: string;
  text: string;
}

interface RadarDraftForm {
  name: string;
  intervalSec: number;
  channelPrefer: string;
  endpointIds?: number[];
  tradingHoursOnly?: boolean;
}

/** 选股工作台（docs/14 P2-4）：多轮对话式选股 + 积木条件编排器双联动；
 * 展示客观盘面总结、静态/板块过滤标签，支持单票实时预警与「一键保存为策略雷达（全市场 Hook）」。 */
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
  const [nl, setNl] = useState("");
  const [turns, setTurns] = useState<string[]>([]);
  const [explain, setExplain] = useState<ExplainNotice | null>(null);
  const [result, setResult] = useState<AIQueryResp | null>(null);
  const [radarOpen, setRadarOpen] = useState(false);
  const [radarForm] = Form.useForm<RadarDraftForm>();

  const errs = cond && meta.data ? validateCondition(cond, meta.data) : [];
  const sortOptions = meta.data?.sort_options ?? FALLBACK_SORT_OPTIONS;
  const resultHasDaily = result ? hasDailyIndicator(result.condition) : false;

  const runScreen = (node: CondNode | null, nextSort = sortBy, nextMarket = market, nextFilters = filters) => {
    if (!node) return notify.warning("先添加至少一个条件");
    if (!meta.data) return;
    const problems = validateCondition(node, meta.data);
    if (problems.length > 0) return notify.warning(problems[0] ?? "条件不完整");
    setExplain(null);
    screen.mutate(
      { condition: node, filters: nextFilters, market: nextMarket, sortBy: nextSort },
      {
        onSuccess: (r) => setResult(r),
        onError: (e) => notify.error(e),
      },
    );
  };

  const sendChat = (inputText?: string) => {
    const q = (inputText ?? nl).trim();
    if (!q) return notify.warning("输入选股要求或追问，如「去掉ST」「按成交额排」");
    chat.mutate(
      { q, prevCondition: cond, prevFilters: filters, prevSortBy: sortBy, market },
      {
        onSuccess: (r) => {
          if (isUnknownCondition(r.condition)) {
            const mode = String(r.condition.mode ?? "unsupported");
            const fallback =
              mode === "off_topic"
                ? "该问题与股票行情筛选无关，试试输入：涨幅大于3%且均线多头"
                : "暂不支持该类条件，目前支持量价、涨跌幅、技术指标（均线/MACD/RSI/新高/连涨）与板块/ST 过滤";
            setExplain({ mode, text: r.explain || fallback });
            return;
          }
          setExplain(null);
          setCond(r.condition);
          setFilters(r.filters ?? {});
          if (r.sort_by) setSortBy(r.sort_by);
          setResult(r);
          setTurns((prev) => [...prev.slice(-4), q]);
          setNl("");
          if (r.changes) notify.success(r.changes);
        },
        onError: (e) => notify.error(e),
      },
    );
  };

  const resetChat = () => {
    setCond(null);
    setFilters({});
    setTurns([]);
    setExplain(null);
    setResult(null);
    setNl("");
  };

  const removeFilterKey = (key: keyof ScreenFilters) => {
    const next = { ...filters };
    delete next[key];
    setFilters(next);
    if (cond) runScreen(cond, sortBy, market, next);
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
    if (!result) return;
    radarForm.setFieldsValue({
      name: describeCondition(result.condition).slice(0, 28) || "AI 选股雷达",
      intervalSec: 60,
      channelPrefer: "webhook",
      endpointIds: [],
      tradingHoursOnly: true,
    });
    setRadarOpen(true);
  };

  const onSaveRadar = (v: RadarDraftForm) => {
    if (!result) return;
    createRadar.mutate(
      {
        name: v.name,
        market: result.market ?? market,
        condition: result.condition,
        filters: Object.keys(filters).length > 0 ? filters : undefined,
        sortBy: result.sort_by ?? sortBy,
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

  const activeFilterEntries: Array<{ key: keyof ScreenFilters; label: string }> = [];
  if (filters.exclude_st) activeFilterEntries.push({ key: "exclude_st", label: "排除 ST/*ST" });
  if (filters.boards?.length) {
    activeFilterEntries.push({
      key: "boards",
      label: `板块：${filters.boards.map((b) => BOARD_LABELS[b] ?? b).join("/")}`,
    });
  }
  if (filters.industries?.length) {
    activeFilterEntries.push({ key: "industries", label: `行业：${filters.industries.join("/")}` });
  }
  if (filters.concepts?.length) {
    activeFilterEntries.push({ key: "concepts", label: `概念：${filters.concepts.join("/")}` });
  }
  if (filters.pe_max != null) activeFilterEntries.push({ key: "pe_max", label: `PE ≤ ${filters.pe_max}` });
  if (filters.pb_max != null) activeFilterEntries.push({ key: "pb_max", label: `PB ≤ ${filters.pb_max}` });
  if (filters.market_cap_max != null) {
    activeFilterEntries.push({ key: "market_cap_max", label: `总市值 ≤ ${fmtVol(filters.market_cap_max)}元` });
  }
  if (filters.turnover_min != null) {
    activeFilterEntries.push({ key: "turnover_min", label: `换手率 ≥ ${filters.turnover_min}%` });
  }
  if (filters.vol_ratio_min != null) {
    activeFilterEntries.push({ key: "vol_ratio_min", label: `量比 ≥ ${filters.vol_ratio_min}` });
  }
  if (filters.main_inflow_min != null) {
    activeFilterEntries.push({ key: "main_inflow_min", label: `主力净流入 ≥ ${fmtVol(filters.main_inflow_min)}元` });
  }
  if (filters.main_inflow_pct_min != null) {
    activeFilterEntries.push({ key: "main_inflow_pct_min", label: `主力占比 ≥ ${filters.main_inflow_pct_min}%` });
  }
  if (filters.roe_min != null) {
    activeFilterEntries.push({ key: "roe_min", label: `ROE ≥ ${filters.roe_min}%` });
  }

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
            {(turns.length > 0 || cond) && (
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
          <Button type="primary" loading={chat.isPending} onClick={() => sendChat()}>
            {cond ? "追问调整" : "AI 选股"}
          </Button>
        </Space.Compact>

        <Space size={6} wrap style={{ marginBottom: 10 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            快捷试问：
          </Typography.Text>
          {QUICK_PROMPTS.map((p) => (
            <Tag key={p} style={{ cursor: "pointer", marginInlineEnd: 0 }} onClick={() => sendChat(p)}>
              {p}
            </Tag>
          ))}
        </Space>

        {turns.length > 0 && (
          <div style={{ marginBottom: 10 }}>
            <Space size={6} wrap>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                对话轨迹：
              </Typography.Text>
              {turns.map((t, i) => (
                // biome-ignore lint/suspicious/noArrayIndexKey: 顺序追加历史轨迹
                <Tag key={i} color="processing" style={{ marginInlineEnd: 0 }}>
                  {i + 1}. {t}
                </Tag>
              ))}
            </Space>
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
              <Tag color="blue" style={{ maxWidth: 460, whiteSpace: "normal", height: "auto" }}>
                {describeCondition(result.condition)}
              </Tag>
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
            pagination={{ pageSize: 10 }}
            loading={screen.isPending || chat.isPending}
            dataSource={result.symbols}
            locale={{ emptyText: "没有匹配的标的" }}
            columns={[
              {
                title: "标的",
                dataIndex: "symbol",
                render: (v: string, row) => (
                  <Space size={6}>
                    <Button
                      type="link"
                      style={{ paddingInline: 0 }}
                      onClick={() => nav(`/chart?symbol=${joinSymbol(result.market ?? market, v)}`)}
                    >
                      {v}
                    </Button>
                    {row.name && <Typography.Text>{row.name}</Typography.Text>}
                    {(row.industry || row.board) && (
                      <Tag style={{ marginInlineEnd: 0 }}>{row.industry || row.board}</Tag>
                    )}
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
              {
                title: "单票实时订阅",
                width: 120,
                render: (_, row) => (
                  <Tooltip
                    title={
                      resultHasDaily
                        ? "含日频技术指标请使用「保存为策略雷达」全市场监听"
                        : "以此条件为此票创建 Flink 实时预警"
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
              },
            ]}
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
          {(hookEndpoints.data?.length ?? 0) > 0 && (
            <Form.Item name="endpointIds" label="绑定自定义多端点（可选，优先于默认通道）">
              <Select
                mode="multiple"
                allowClear
                placeholder="选择一个或多个自定义 Hook 端点"
                options={(hookEndpoints.data ?? []).map((ep) => ({
                  value: ep.id,
                  label: `${ep.name} (${ep.endpointType})`,
                }))}
              />
            </Form.Item>
          )}
          <Form.Item name="tradingHoursOnly" label="仅在 A 股交易时段自动扫描" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
}
