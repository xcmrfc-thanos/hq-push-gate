import {
  type AIChatPrevSummary,
  type AIQueryResp,
  type CondNode,
  type CreateRadarInput,
  conditionToRuleInput,
  describeCondition,
  describeScreenFilters,
  type GroupKey,
  hasDailyIndicator,
  isUnknownCondition,
  type ScreenerTemplate,
  type ScreenFilters,
  validateCondition,
} from "@hq/shared";
import { aiMetaQuery, queryKeys, useInvalidatingMutation } from "@hq/web-core";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { api } from "@/shared/api";
import { toast } from "@/shared/ui/toast";
import { compactPrevSummary } from "../lib/chat-summary";
import { compileDrafts, type LeafDraft } from "../lib/compile";

export const RESULT_LIMIT = 20;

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

interface ChatTurnInput {
  q: string;
  prevCondition: CondNode | null;
  prevFilters: ScreenFilters;
  prevSortBy: string;
  prevSummary: AIChatPrevSummary | undefined;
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

/** H5 AI 选股无头状态 Hook：集中管理多轮对话、条件编译、撤回栈、模板直选与策略雷达保存。 */
export function useH5Screener() {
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
        prev_summary: arg.prevSummary,
        market: arg.market,
        limit: RESULT_LIMIT,
      }),
  });
  const screen = useMutation({
    mutationFn: (arg: ScreenInput) =>
      api.aiScreen(arg.condition, RESULT_LIMIT, { market: arg.market, sortBy: arg.sortBy, filters: arg.filters }),
  });
  const createRule = useInvalidatingMutation(api.createRule.bind(api), [queryKeys.rules()]);
  const createRadar = useInvalidatingMutation(
    (input: CreateRadarInput) => api.createRadar(input),
    [queryKeys.radars()],
  );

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

  const pushHistory = (snap: ScreenSnapshot) => setHistory((prev) => [...prev.slice(-9), snap]);
  const snapshot = (): ScreenSnapshot => ({ cond, filters, market, sortBy, result, turns, explain });

  const patchDraft = (idx: number, next: Partial<LeafDraft>) =>
    setDrafts(items.map((x, i) => (i === idx ? { ...x, ...next } : x)));
  const setDraftValue = (idx: number, name: string, v: string | boolean | undefined) => {
    const item = items[idx];
    if (item) patchDraft(idx, { values: { ...item.values, [name]: v } });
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
    const before = snapshot();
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

  const sendChat = (inputText?: string) => {
    if (chat.isPending) return;
    const q = (inputText ?? nl).trim();
    if (!q) return toast.info("输入选股要求或追问，如「去掉ST」「按成交额排」");
    const before = snapshot();
    chat.mutate(
      {
        q,
        prevCondition: cond,
        prevFilters: filters,
        prevSortBy: sortBy,
        prevSummary: compactPrevSummary(result),
        market,
      },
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

  const applyTemplate = (t: ScreenerTemplate) =>
    runScreen(t.condition, t.sortBy, market, t.filters ?? {}, { commitFilters: true });

  const runCompiled = () => {
    const condition = compileDrafts(items, joiner);
    if (!condition) return toast.info("先添加条件");
    runScreen(condition);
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

  const changeMarket = (next: string) => {
    setMarket(next);
    if (cond && result) runScreen(cond, sortBy, next, filters);
  };

  const changeSortBy = (next: string) => {
    setSortBy(next);
    if (cond && result) runScreen(cond, next, market, filters);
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
    const node = (cond ?? result.condition) as CondNode;
    setRadarName(describeCondition(node).slice(0, 28) || "AI 选股雷达");
    setRadarInterval("60");
    setRadarChannel("webhook");
    setRadarTradingHours(true);
    setRadarOpen(true);
  };

  const saveRadar = () => {
    if (!result) return;
    const node = (cond ?? result.condition) as CondNode;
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

  return {
    meta,
    types,
    items,
    joiner,
    setJoiner,
    setDrafts,
    patchDraft,
    setDraftValue,
    pickerIdx,
    setPickerIdx,
    cond,
    filters,
    activeFilters,
    boardOptions,
    market,
    sortBy,
    sortOptions,
    nl,
    setNl,
    turns,
    explain,
    setExplain,
    result,
    resultHasDaily,
    canUndo: history.length > 0,
    chatPending: chat.isPending,
    screenPending: screen.isPending,
    subscribingSymbol: createRule.isPending ? (createRule.variables?.symbol ?? null) : null,
    saveRadarPending: createRadar.isPending,
    previewQuery,
    radarOpen,
    setRadarOpen,
    radarName,
    setRadarName,
    radarInterval,
    setRadarInterval,
    radarChannel,
    setRadarChannel,
    radarTradingHours,
    setRadarTradingHours,
    applyTemplate,
    runCompiled,
    sendChat,
    resetChat,
    undoLastTurn,
    applyFilters,
    removeFilterKey,
    changeMarket,
    changeSortBy,
    subscribe,
    openSaveRadar,
    saveRadar,
  };
}
