import {
  type AIQueryResp,
  type CondNode,
  conditionToRuleInput,
  describeCondition,
  describeScreenFilters,
  FALLBACK_SORTS,
  hasDailyIndicator,
  isUnknownCondition,
  joinSymbol,
  type ScreenFilters,
  validateCondition,
} from "@hq/shared";
import { downloadTextFile, watchlistStore } from "@hq/web-core";
import { Form } from "antd";
import { useRef, useState } from "react";
import { useCreateRadar, useHookEndpoints } from "@/features/hooks";
import { useCreateRule } from "@/features/rules";
import { useNotify } from "@/shared/ui/notify";
import { RESULT_LIMIT, useAIChat, useAIMeta, useFrequencyPreview, useScreen } from "../api/screener";
import { type ChatBubble, type ChatSnapshot, compactSummary, describeAssistantReply } from "../lib/chat";
import { assessFrequency } from "../lib/frequency";
import { filterEnabledEndpoints } from "../lib/radar";
import { autoVisibleColumnKeys, buildScreenerCsv, type ExtraColumnKey } from "../lib/table-columns";
import type { ScreenerTemplatePayload } from "../ui/template-gallery";

export interface ExplainNotice {
  mode: string;
  text: string;
}

export interface RadarDraftForm {
  name: string;
  intervalSec: number;
  channelPrefer: string;
  endpointIds?: string[];
  tradingHoursOnly?: boolean;
}

/** AI 选股工作台 Headless 控制器：统一管理多轮对话、条件编排、动态列、批量自选与雷达保存。 */
export function useScreenerWorkbench() {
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
  const sortOptions = meta.data?.sort_options ?? [...FALLBACK_SORTS];
  const resultHasDaily = result ? hasDailyIndicator(result.condition) : false;
  const activeFilterEntries = describeScreenFilters(filters);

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
        prevSummary: compactSummary(result),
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

  const changeMarket = (nextMarket: string) => {
    setMarket(nextMarket);
    if (cond && result) runScreen(cond, sortBy, nextMarket);
  };

  const changeSortBy = (nextSort: string) => {
    setSortBy(nextSort);
    if (cond && result) runScreen(cond, nextSort, market);
  };

  const changeLimit = (nextLimit: number) => {
    setLimit(nextLimit);
    if (cond && result) runScreen(cond, sortBy, market, filters, nextLimit);
  };

  const exportCsv = () => {
    if (!result) return;
    downloadTextFile(
      `ai-screener-${result.market ?? market}.csv`,
      buildScreenerCsv(result.symbols, visibleExtraKeys),
      "text/csv;charset=utf-8",
    );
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
      onSuccess: () => notify.success(`${symbol} 预警规则已创建`),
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

  return {
    meta,
    screen,
    chat,
    createRule,
    createRadar,
    cond,
    setCond,
    filters,
    setFilters,
    market,
    sortBy,
    limit,
    nl,
    setNl,
    bubbles,
    snapshots,
    explain,
    setExplain,
    result,
    visibleExtraKeys,
    setVisibleExtraKeys,
    selectedRowKeys,
    setSelectedRowKeys,
    radarOpen,
    setRadarOpen,
    radarForm,
    enabledEndpoints,
    frequency,
    freqAssessment,
    errs,
    sortOptions,
    resultHasDaily,
    activeFilterEntries,
    runScreen,
    sendChat,
    undoChat,
    resetChat,
    removeFilterKey,
    applyTemplate,
    changeMarket,
    changeSortBy,
    changeLimit,
    exportCsv,
    addSelectedToWatchlist,
    subscribe,
    openSaveRadar,
    onSaveRadar,
  };
}
