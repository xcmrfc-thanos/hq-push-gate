import {
  type AIQueryResp,
  type CondNode,
  type CreateRadarInput,
  conditionToRuleInput,
  describeCondition,
  fmtPrice,
  fmtVol,
  type GroupKey,
  hasDailyIndicator,
  isUnknownCondition,
  MARKETS,
  marketLabel,
  SCREENER_TEMPLATES,
  type ScreenerTemplate,
  type ScreenFilters,
  validateCondition,
} from "@hq/shared";
import { aiMetaQuery, queryKeys, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Button,
  Card,
  ErrorBlock,
  Input,
  List,
  NoticeBar,
  Picker,
  Popup,
  Radio,
  Selector,
  Switch,
  Tag,
} from "antd-mobile";
import { type ComponentProps, useState } from "react";
import { api } from "@/shared/api";
import { PctText } from "@/shared/ui/pct-text";
import { toast } from "@/shared/ui/toast";
import { compileDrafts, type LeafDraft } from "../lib/compile";
import { describeResultBadges } from "../lib/result-badges";
import { describeScreenFilters } from "../lib/screen-filters";

const RESULT_LIMIT = 20;

const FALLBACK_SORTS = [
  { value: "pct_desc", label: "涨幅↓" },
  { value: "pct_asc", label: "跌幅↓" },
  { value: "amount_desc", label: "成交额↓" },
  { value: "volume_desc", label: "成交量↓" },
  { value: "last_desc", label: "股价↓" },
  { value: "last_asc", label: "股价↑" },
];

const DEFAULT_BOARDS = [
  { value: "MAIN", label: "主板" },
  { value: "CHINEXT", label: "创业板" },
  { value: "STAR", label: "科创板" },
  { value: "BSE", label: "北交所" },
];

const QUICK_PROMPTS = ["涨幅超过3%且成交额大于1亿", "排除ST，只要主板", "叠加均线多头排列", "按成交额排序"];

const INTERVAL_OPTIONS = [
  { label: "每 30 秒", value: "30" },
  { label: "每 1 分钟", value: "60" },
  { label: "每 5 分钟", value: "300" },
  { label: "每 30 分钟", value: "1800" },
];

const CHANNEL_OPTIONS = [
  { label: "Webhook", value: "webhook" },
  { label: "飞书", value: "feishu" },
  { label: "钉钉", value: "dd" },
  { label: "邮件", value: "email" },
];

interface ChatTurnInput {
  q: string;
  prevCondition: CondNode | null;
  prevFilters: ScreenFilters;
  prevSortBy: string;
  market: string;
}

interface ScreenInput {
  condition: CondNode;
  filters: ScreenFilters;
  market: string;
  sortBy: string;
}

interface ScreenSnapshot {
  cond: CondNode | null;
  filters: ScreenFilters;
  market: string;
  sortBy: string;
  result: AIQueryResp | null;
  turns: string[];
  explain: string | null;
}

/** H5 AI 选股工作台：多轮对话式选股（api.aiChat）+ 市场切换 + 筛选器 + 客观盘面总结；
 * 日频指标结果禁用单票订阅并引导一键「保存为策略雷达」（api.createRadar），消除死胡同断层。 */
export function ScreenerPage() {
  const meta = useQuery(aiMetaQuery(api));
  const [drafts, setDrafts] = useState<LeafDraft[] | null>(null);
  const [joiner, setJoiner] = useState<GroupKey>("all");
  const [cond, setCond] = useState<CondNode | null>(null);
  const [filters, setFilters] = useState<ScreenFilters>({});
  const [market, setMarket] = useState("A_SHARE");
  const [sortBy, setSortBy] = useState("pct_desc");
  const [nl, setNl] = useState("");
  const [turns, setTurns] = useState<string[]>([]);
  const [explain, setExplain] = useState<string | null>(null);
  const [result, setResult] = useState<AIQueryResp | null>(null);
  const [pickerIdx, setPickerIdx] = useState<number | null>(null);
  const [radarOpen, setRadarOpen] = useState(false);
  const [radarName, setRadarName] = useState("");
  const [radarInterval, setRadarInterval] = useState("60");
  const [radarChannel, setRadarChannel] = useState("webhook");
  const [radarTradingHours, setRadarTradingHours] = useState(true);
  const [history, setHistory] = useState<ScreenSnapshot[]>([]);

  const chat = useMutation({
    mutationFn: (arg: ChatTurnInput) =>
      api.aiChat({
        q: arg.q,
        prev_condition: arg.prevCondition,
        prev_filters: Object.keys(arg.prevFilters).length > 0 ? arg.prevFilters : undefined,
        prev_sort_by: arg.prevSortBy,
        market: arg.market,
        limit: RESULT_LIMIT,
      }),
  });
  const screen = useMutation({
    mutationFn: (arg: ScreenInput) =>
      api.aiScreen(arg.condition, RESULT_LIMIT, {
        market: arg.market,
        sortBy: arg.sortBy,
        filters: arg.filters,
      }),
  });
  const createRule = useInvalidatingMutation(api.createRule.bind(api), [queryKeys.rules()]);
  const createRadar = useInvalidatingMutation(
    (input: CreateRadarInput) => api.createRadar(input),
    [queryKeys.radars()],
  );

  const pushHistory = (snap: ScreenSnapshot) => setHistory((prev) => [...prev.slice(-9), snap]);
  const radarNode = result ? ((cond ?? result.condition) as CondNode) : null;
  const radarFilters = result?.filters ?? filters;
  const radarMarket = result?.market ?? market;
  const previewQuery = useQuery({
    queryKey: ["ai", "preview-frequency", 30, radarNode, radarFilters, radarMarket],
    enabled: radarOpen && radarNode !== null,
    queryFn: () => {
      if (!radarNode) return Promise.reject(new Error("no condition"));
      return api.aiPreviewFrequency({
        condition: radarNode,
        ...(Object.keys(radarFilters).length > 0 ? { filters: radarFilters } : {}),
        market: radarMarket,
        days: 30,
      });
    },
  });

  const types = meta.data?.query_types ?? [];
  const items = drafts ?? (types[0] ? [{ meta: types[0], values: {} }] : []);
  const sortOptions = meta.data?.sort_options ?? FALLBACK_SORTS;
  const boardOptions = meta.data?.filter_options?.boards ?? DEFAULT_BOARDS;
  const activeFilters = describeScreenFilters(filters);
  const resultHasDaily = result ? hasDailyIndicator(result.condition) : false;

  const patch = (idx: number, next: Partial<LeafDraft>) =>
    setDrafts(items.map((x, i) => (i === idx ? { ...x, ...next } : x)));
  const setValue = (idx: number, name: string, v: string | boolean | undefined) => {
    const item = items[idx];
    if (item) patch(idx, { values: { ...item.values, [name]: v } });
  };

  const runScreen = (
    node: CondNode | null,
    nextSort = sortBy,
    nextMarket = market,
    nextFilters = filters,
    opts?: { commitFilters?: boolean },
  ) => {
    if (!node) return toast.info("先添加至少一个条件");
    if (!meta.data) return;
    const problems = validateCondition(node, meta.data);
    if (problems.length > 0) return toast.info(problems[0] ?? "条件不完整");
    const before: ScreenSnapshot = { cond, filters, market, sortBy, result, turns, explain };
    setExplain(null);
    screen.mutate(
      { condition: node, filters: nextFilters, market: nextMarket, sortBy: nextSort },
      {
        onSuccess: (r) => {
          pushHistory(before);
          if (opts?.commitFilters) setFilters(nextFilters);
          setResult(r);
          setCond(r.condition);
          setSortBy(r.sort_by ?? nextSort);
        },
        onError: (e) => toast.error(e),
      },
    );
  };

  const applyTemplate = (t: ScreenerTemplate) => {
    runScreen(t.condition, t.sortBy, market, t.filters ?? {}, { commitFilters: true });
  };

  const run = () => {
    const condition = compileDrafts(items, joiner);
    if (!condition) return toast.info("先添加条件");
    runScreen(condition);
  };

  const sendChat = (inputText?: string) => {
    if (chat.isPending) return;
    const q = (inputText ?? nl).trim();
    if (!q) return toast.info("输入选股要求或追问，如「去掉ST」「按成交额排」");
    const before: ScreenSnapshot = { cond, filters, market, sortBy, result, turns, explain };
    chat.mutate(
      { q, prevCondition: cond, prevFilters: filters, prevSortBy: sortBy, market },
      {
        onSuccess: (r) => {
          if (isUnknownCondition(r.condition)) {
            const mode = String((r.condition as CondNode).mode ?? "unsupported");
            const fallback =
              mode === "off_topic"
                ? "该问题与股票行情筛选无关，试试输入：涨幅大于3%且均线多头"
                : "暂不支持该类条件，目前支持量价、涨跌幅、技术指标（均线/MACD/RSI/新高/连涨）与板块/ST 过滤";
            setExplain(r.explain || fallback);
            return;
          }
          pushHistory(before);
          setExplain(null);
          setCond(r.condition);
          setFilters(r.filters ?? {});
          if (r.sort_by) setSortBy(r.sort_by);
          setResult(r);
          setTurns((prev) => [...prev.slice(-4), q]);
          setNl("");
          if (r.changes) toast.success(r.changes);
        },
        onError: (e) => toast.error(e),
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
    setHistory([]);
  };

  const undoLastTurn = () => {
    const prev = history[history.length - 1];
    if (!prev) return;
    setHistory((h) => h.slice(0, -1));
    setCond(prev.cond);
    setFilters(prev.filters);
    setMarket(prev.market);
    setSortBy(prev.sortBy);
    setResult(prev.result);
    setTurns(prev.turns);
    setExplain(prev.explain);
    setNl("");
  };

  const applyFilters = (next: ScreenFilters) => {
    setFilters(next);
    if (cond && result) runScreen(cond, sortBy, market, next);
  };

  const removeFilterKey = (key: keyof ScreenFilters) => {
    const next = { ...filters };
    delete next[key];
    applyFilters(next);
  };

  const subscribe = (symbol: string) => {
    if (!result) return;
    const mapped = conditionToRuleInput(result.condition, result.market ?? market, symbol);
    if (!mapped.ok) return toast.info(mapped.reason);
    createRule.mutate(mapped.rule, {
      onSuccess: () => toast.success(`${symbol} 预警已创建`),
      onError: (e) => toast.error(e),
    });
  };

  const openSaveRadar = () => {
    if (!result) return;
    const node = (cond ?? (result.condition as CondNode)) as CondNode;
    setRadarName(describeCondition(node).slice(0, 28) || "AI 选股雷达");
    setRadarInterval("60");
    setRadarChannel("webhook");
    setRadarTradingHours(true);
    setRadarOpen(true);
  };

  const saveRadar = () => {
    if (!result) return;
    const node = (cond ?? (result.condition as CondNode)) as CondNode;
    const name = radarName.trim();
    if (!name) return toast.info("请输入雷达名称");
    if (meta.data) {
      const problems = validateCondition(node, meta.data);
      if (problems.length > 0) return toast.info(problems[0] ?? "条件不完整");
    }
    const nextFilters = result.filters ?? filters;
    createRadar.mutate(
      {
        name,
        market: result.market ?? market,
        condition: node,
        filters: Object.keys(nextFilters).length > 0 ? nextFilters : undefined,
        sortBy: result.sort_by ?? sortBy,
        intervalSec: Number(radarInterval),
        channelPrefer: radarChannel,
        tradingHoursOnly: radarTradingHours,
      },
      {
        onSuccess: () => {
          setRadarOpen(false);
          toast.success("策略雷达已保存");
        },
        onError: (e) => toast.error(e),
      },
    );
  };

  if (meta.isError) {
    return (
      <ErrorBlock status="default" title="条件元数据加载失败" description="">
        <Button color="primary" size="small" onClick={() => void meta.refetch()}>
          重试
        </Button>
      </ErrorBlock>
    );
  }

  const typeColumns: ComponentProps<typeof Picker>["columns"] = [types.map((t) => ({ label: t.label, value: t.type }))];

  return (
    <div style={{ padding: 12 }}>
      <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between", marginBottom: 4 }}>
        <span style={{ fontSize: 12, color: "#666" }}>精选策略模板</span>
        <Button size="mini" fill="outline" disabled={history.length === 0} onClick={undoLastTurn}>
          撤回上一轮
        </Button>
      </div>
      <div style={{ display: "flex", gap: 6, overflowX: "auto", paddingBottom: 4, marginBottom: 8 }}>
        {SCREENER_TEMPLATES.map((t) => (
          <Tag
            key={t.id}
            color="primary"
            fill="outline"
            style={{ flexShrink: 0, whiteSpace: "nowrap" }}
            onClick={() => applyTemplate(t)}
          >
            {t.name}
          </Tag>
        ))}
      </div>
      <div style={{ display: "flex", gap: 6, marginBottom: 8 }}>
        <Input
          placeholder={cond ? "多轮追问：如「去掉ST」「按成交额排」" : "AI 选股/问答：如 涨幅>3%且成交额>1亿"}
          value={nl}
          onChange={setNl}
          onEnterPress={() => sendChat()}
          clearable
          maxLength={500}
          style={{ flex: 1 }}
        />
        <Button
          size="small"
          color="primary"
          fill="outline"
          loading={chat.isPending}
          disabled={chat.isPending}
          onClick={() => sendChat()}
        >
          {cond ? "追问" : "AI 选股"}
        </Button>
      </div>

      <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginBottom: 8 }}>
        {QUICK_PROMPTS.map((p) => (
          <Tag key={p} color="primary" fill="outline" onClick={chat.isPending ? undefined : () => sendChat(p)}>
            {p}
          </Tag>
        ))}
        {(turns.length > 0 || cond) && (
          <Button size="mini" onClick={resetChat}>
            新对话
          </Button>
        )}
      </div>

      {turns.length > 0 && (
        <div className="cond-summary">
          对话轨迹：
          {turns.map((t, i) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 顺序追加历史轨迹
            <Tag key={i} color="primary" fill="outline" style={{ marginLeft: 4 }}>
              {i + 1}. {t}
            </Tag>
          ))}
        </div>
      )}

      {explain && (
        <div style={{ marginBottom: 8 }}>
          <NoticeBar content={explain} color="info" wrap closeable onClose={() => setExplain(null)} />
        </div>
      )}

      <div style={{ marginBottom: 8 }}>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>市场</div>
        <Selector
          options={MARKETS.map((m) => ({ label: marketLabel(m), value: m }))}
          value={[market]}
          onChange={(v) => {
            const next = v[0];
            if (!next) return;
            setMarket(next);
            if (cond && result) runScreen(cond, sortBy, next, filters);
          }}
        />
      </div>

      <div style={{ marginBottom: 8 }}>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>排序</div>
        <Selector
          options={sortOptions}
          value={[sortBy]}
          onChange={(v) => {
            const next = v[0];
            if (!next) return;
            setSortBy(next);
            if (cond && result) runScreen(cond, next, market, filters);
          }}
        />
      </div>

      <Card title="筛选器" style={{ marginBottom: 10 }}>
        <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 8 }}>
          <Switch
            checked={filters.exclude_st === true}
            onChange={(v) => {
              const next = { ...filters };
              if (v) next.exclude_st = true;
              else delete next.exclude_st;
              applyFilters(next);
            }}
            checkedText="排除 ST"
            uncheckedText="排除 ST"
          />
        </div>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>板块</div>
        <Selector
          multiple
          options={boardOptions}
          value={filters.boards ?? []}
          onChange={(v) => {
            const next = { ...filters };
            if (v.length > 0) next.boards = v;
            else delete next.boards;
            applyFilters(next);
          }}
        />
        {activeFilters.length > 0 && (
          <div style={{ display: "flex", gap: 6, flexWrap: "wrap", marginTop: 8 }}>
            {activeFilters.map((f) => (
              <Button key={f.key} size="mini" fill="outline" onClick={() => removeFilterKey(f.key)}>
                {f.label} ✕
              </Button>
            ))}
          </div>
        )}
      </Card>

      {meta.data && (
        <Card title="积木条件（可选微调）" style={{ marginBottom: 10 }}>
          {items.map((it, idx) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: 草稿行无稳定 id，输入均受控
            <div key={idx} className="cond-row">
              <Button size="mini" fill="outline" onClick={() => setPickerIdx(idx)}>
                {it.meta.label}
              </Button>
              {it.meta.fields.map((f) => {
                if (f.type === "float") {
                  return (
                    <Input
                      key={f.name}
                      inputMode="decimal"
                      placeholder={f.label}
                      aria-label={f.label}
                      value={typeof it.values[f.name] === "string" ? (it.values[f.name] as string) : ""}
                      onChange={(v) => setValue(idx, f.name, v === "" ? undefined : v)}
                      style={{ width: 92 }}
                    />
                  );
                }
                if (f.type === "enum") {
                  return (
                    <Selector
                      key={f.name}
                      options={(f.values ?? []).map((v) => ({ label: v, value: v }))}
                      value={typeof it.values[f.name] === "string" ? [it.values[f.name] as string] : []}
                      onChange={(v) => setValue(idx, f.name, v[v.length - 1])}
                    />
                  );
                }
                return (
                  <Switch
                    key={f.name}
                    checked={it.values[f.name] === true}
                    onChange={(v) => setValue(idx, f.name, v)}
                    checkedText={f.label}
                    uncheckedText={f.label}
                  />
                );
              })}
              <Button
                size="mini"
                fill="none"
                color="danger"
                aria-label="删除条件"
                onClick={() => setDrafts(items.filter((_, i) => i !== idx))}
              >
                ✕
              </Button>
            </div>
          ))}
          <div style={{ display: "flex", gap: 8, alignItems: "center", flexWrap: "wrap" }}>
            <Button
              size="mini"
              color="primary"
              fill="outline"
              disabled={items.length >= (meta.data.groups?.max_items ?? 10) || !types[0]}
              onClick={() => types[0] && setDrafts([...items, { meta: types[0], values: {} }])}
            >
              + 条件
            </Button>
            {items.length > 1 && (
              <Radio.Group value={joiner} onChange={(v) => setJoiner(v as GroupKey)}>
                <Radio value="all" style={{ "--font-size": "13px" }}>
                  且
                </Radio>
                <Radio value="any" style={{ "--font-size": "13px" }}>
                  或
                </Radio>
              </Radio.Group>
            )}
          </div>
        </Card>
      )}

      <Button block color="primary" loading={screen.isPending} disabled={!meta.data} onClick={run}>
        立即选股
      </Button>

      {result?.summary && (
        <Card title="盘面客观汇总" style={{ marginTop: 10 }}>
          <div style={{ display: "flex", gap: 16, flexWrap: "wrap", marginBottom: 8 }}>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>{result.summary.total}</div>
              <div style={{ fontSize: 12, color: "#666" }}>命中标的</div>
            </div>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>
                <PctText value={result.summary.avg_pct} />
              </div>
              <div style={{ fontSize: 12, color: "#666" }}>平均涨跌幅</div>
            </div>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>
                {result.summary.up_count} / {result.summary.down_count}
              </div>
              <div style={{ fontSize: 12, color: "#666" }}>涨 / 跌</div>
            </div>
            {result.summary.total_amount > 0 && (
              <div>
                <div style={{ fontSize: 18, fontWeight: 600 }}>{fmtVol(result.summary.total_amount)}元</div>
                <div style={{ fontSize: 12, color: "#666" }}>累计成交额</div>
              </div>
            )}
          </div>
          {result.summary.highlights.map((h) => (
            <div key={h} style={{ fontSize: 13, marginBottom: 2 }}>
              • {h}
            </div>
          ))}
          <div style={{ fontSize: 12, color: "#999", marginTop: 6 }}>{result.summary.disclaimer}</div>
        </Card>
      )}

      {result && (
        <>
          <div className="cond-summary">
            条件：{describeCondition(result.condition)}
            {result.changes ? `｜${result.changes}` : ""}
          </div>
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap", marginBottom: 8 }}>
            <Button size="small" color="primary" onClick={openSaveRadar}>
              保存为策略雷达
            </Button>
            {resultHasDaily && (
              <Tag color="warning" fill="outline">
                含日频指标，仅支持策略雷达
              </Tag>
            )}
          </div>
          {resultHasDaily && (
            <div style={{ marginBottom: 8 }}>
              <NoticeBar
                content="该结果含日频技术指标，不支持单票实时预警；请点击「保存为策略雷达」全市场监听"
                color="alert"
                wrap
              />
            </div>
          )}
          <List>
            {result.symbols.map((r) => {
              const badges = describeResultBadges(r);
              return (
                <List.Item
                  key={r.symbol}
                  extra={
                    resultHasDaily ? (
                      <Tag color="default" fill="outline">
                        仅雷达
                      </Tag>
                    ) : (
                      <Button
                        size="mini"
                        color="primary"
                        fill="outline"
                        loading={createRule.isPending && createRule.variables?.symbol === r.symbol}
                        onClick={() => subscribe(r.symbol)}
                      >
                        订阅
                      </Button>
                    )
                  }
                  description={
                    <>
                      <div>
                        价 {fmtPrice(r.last)}｜涨跌 <PctText value={r.pct} />
                        {typeof r.amount === "number" && r.amount > 0 ? `｜额 ${fmtVol(r.amount)}元` : ""}｜量{" "}
                        {fmtVol(r.volume)}
                        {r.hit_reason ? `｜${r.hit_reason}` : ""}
                      </div>
                      {badges.length > 0 && (
                        <div style={{ display: "flex", gap: 4, flexWrap: "wrap", marginTop: 4 }}>
                          {badges.map((b) => (
                            <Tag key={b.key} fill="outline" style={{ fontSize: 11 }}>
                              {b.label}
                            </Tag>
                          ))}
                        </div>
                      )}
                    </>
                  }
                >
                  {r.symbol}
                  {r.name ? ` ${r.name}` : ""}
                </List.Item>
              );
            })}
          </List>
          {result.symbols.length === 0 && <div className="empty-hint">没有匹配的标的</div>}
        </>
      )}

      <Picker
        visible={pickerIdx !== null}
        onClose={() => setPickerIdx(null)}
        value={pickerIdx !== null && items[pickerIdx] ? [items[pickerIdx].meta.type] : []}
        columns={typeColumns}
        onConfirm={(val) => {
          const tm = types.find((x) => x.type === val[0]);
          if (tm && pickerIdx !== null) patch(pickerIdx, { meta: tm, values: {} });
          setPickerIdx(null);
        }}
      />

      <Popup
        visible={radarOpen}
        onClose={() => setRadarOpen(false)}
        onMaskClick={() => setRadarOpen(false)}
        bodyStyle={{ borderTopLeftRadius: 12, borderTopRightRadius: 12, padding: 16 }}
      >
        <h3 style={{ marginTop: 0, marginBottom: 12 }}>保存为策略雷达</h3>
        <div
          style={{
            marginBottom: 12,
            padding: "8px 10px",
            background: "#f7f8fa",
            borderRadius: 8,
            fontSize: 12,
            color: "#555",
          }}
        >
          {previewQuery.isFetching ? (
            "正在评估近 30 天命中频次…"
          ) : previewQuery.data ? (
            <>
              近 30 天日均命中 <strong>{previewQuery.data.avg_daily}</strong> 只（最高 {previewQuery.data.max_daily} /
              最低 {previewQuery.data.min_daily}）
              {previewQuery.data.note ? (
                <div style={{ marginTop: 2, color: "#888" }}>{previewQuery.data.note}</div>
              ) : null}
            </>
          ) : previewQuery.isError ? (
            "频次预览暂不可用"
          ) : (
            "打开后将评估近 30 天命中频次"
          )}
        </div>
        <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>雷达名称</div>
        <Input value={radarName} onChange={setRadarName} maxLength={64} placeholder="如：主板均线多头放量雷达" />
        <div style={{ fontSize: 12, color: "#666", margin: "12px 0 4px" }}>全市场扫描间隔</div>
        <Selector
          options={INTERVAL_OPTIONS}
          value={[radarInterval]}
          onChange={(v) => {
            const next = v[0];
            if (next) setRadarInterval(next);
          }}
        />
        <div style={{ fontSize: 12, color: "#666", margin: "12px 0 4px" }}>默认兜底通道</div>
        <Selector
          options={CHANNEL_OPTIONS}
          value={[radarChannel]}
          onChange={(v) => {
            const next = v[0];
            if (next) setRadarChannel(next);
          }}
        />
        <div style={{ display: "flex", alignItems: "center", gap: 8, margin: "14px 0" }}>
          <Switch
            checked={radarTradingHours}
            onChange={setRadarTradingHours}
            checkedText="仅交易时段"
            uncheckedText="仅交易时段"
          />
        </div>
        <div style={{ display: "flex", gap: 10 }}>
          <Button block onClick={() => setRadarOpen(false)}>
            取消
          </Button>
          <Button block color="primary" loading={createRadar.isPending} onClick={saveRadar}>
            保存
          </Button>
        </div>
      </Popup>
    </div>
  );
}
