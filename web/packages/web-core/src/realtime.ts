import {
  type ApiClient,
  ApiError,
  DeliveryDeduper,
  isUnauthorized,
  type KlinePush,
  QuoteSocket,
  type QuoteSocketOptions,
  type SocketState,
} from "@hq/api-client";
import {
  type AlertPush,
  alertRecordToPush,
  type QuotePush,
  snapshotRowsToQuotes,
  splitSymbol,
  WS_LIMITS,
} from "@hq/shared";
import { useEffect } from "react";
import { create, type StoreApi, type UseBoundStore } from "zustand";
import { useShallow } from "zustand/react/shallow";
import type { SessionStore } from "./session";

/** 告警条目。ACK 是「送达回执」（收到即自动回执，docs/architecture/03-data-and-contracts.md §7-2）；read 是本地「已读」，与服务端状态无关。 */
export interface AlertItem extends AlertPush {
  read: boolean;
  receivedAt: number;
}

export interface RealtimeState {
  connection: SocketState;
  /** 最近一次 WS ping/pong 测得的 RTT（毫秒），供连接状态徽章展示 */
  lastRttMs: number | null;
  /** key: "A_SHARE:600000"，仅包含当前订阅中的标的 */
  quotes: Record<string, QuotePush>;
  /** 按触发时间倒序，有上限 */
  alerts: AlertItem[];
}

export type RealtimeStore = UseBoundStore<StoreApi<RealtimeState>>;

export interface Realtime {
  store: RealtimeStore;
  /** 建连（登录后）；重复调用无副作用 */
  start(): void;
  /** 断连（保留订阅与数据，供 StrictMode 重挂载/重新登录续用） */
  stop(): void;
  /** 登出：断连并清空行情/告警/去重集合，避免跨账号串数据 */
  reset(): void;
  setToken(token: string | null): void;
  /** 订阅标的（引用计数）；仅当连接已 open 时立即 REST 拉快照兜底（避免首屏建连重复拉取）；返回取消函数 */
  subscribe(keys: readonly string[]): () => void;
  /** 复用全局单条 QuoteSocket 订阅周期 K 线闭合帧（period 支持 "1m"/"5m"/"1d"、"kline@5m" 或分钟数 1/5/1440）；返回取消函数 */
  subscribeKline(symbolKey: string, period: string | number, handler: (kline: KlinePush) => void): () => void;
  /** REST 校准快照（默认全部订阅中的标的；下拉刷新等场景） */
  refreshSnapshots(keys?: readonly string[]): Promise<void>;
  markRead(deliveryIds: readonly string[]): void;
  markAllRead(): void;
}

export interface RealtimeOptions {
  api: ApiClient;
  wsUrl: string;
  alertCap?: number;
  socketOptions?: Omit<QuoteSocketOptions, "deduper">;
}

const PULL_PAGE_SIZE = 100;
const PULL_MAX_PAGES = 10;
const FALLBACK_FLUSH_MS = 16;

const PERIOD_MINUTES_TO_KEY: Readonly<Record<number, string>> = {
  1: "1m",
  3: "3m",
  5: "5m",
  15: "15m",
  30: "30m",
  60: "60m",
  1440: "1d",
};

const PERIOD_KEY_TO_MINUTES: Readonly<Record<string, number>> = {
  "1m": 1,
  "3m": 3,
  "5m": 5,
  "15m": 15,
  "30m": 30,
  "60m": 60,
  "1d": 1440,
};

function resolveKlinePeriod(period: string | number): { channel: string; minutes: number | null } {
  if (typeof period === "number") {
    const key = PERIOD_MINUTES_TO_KEY[period] ?? `${period}m`;
    return { channel: `kline@${key}`, minutes: period };
  }
  const stripped = period.startsWith("kline@") ? period.slice("kline@".length) : period;
  return {
    channel: `kline@${stripped}`,
    minutes: PERIOD_KEY_TO_MINUTES[stripped] ?? null,
  };
}

/**
 * 实时数据层（pc / h5 共用）：WS 生命周期 + 行情/告警 store + 重连恢复。
 * 恢复流程（docs/architecture/03-data-and-contracts.md §7-3）：连上即恢复订阅，同时 REST 校准快照（新 ts 覆盖旧 ts，乱序无害）
 * 并按游标补拉未 ACK 的告警；补拉到的投递与 WS 推送共用去重集合与限速 ACK 队列。
 */
export function createRealtime({ api, wsUrl, alertCap = 500, socketOptions }: RealtimeOptions): Realtime {
  const store: RealtimeStore = create<RealtimeState>(() => ({
    connection: "closed",
    lastRttMs: null,
    quotes: {},
    alerts: [],
  }));
  const deduper = new DeliveryDeduper();
  let pulling = false;
  let pendingQuotes = new Map<string, QuotePush>();
  let flushRafId: number | null = null;
  let flushTimerId: ReturnType<typeof setTimeout> | null = null;

  const cancelQuoteFlush = () => {
    if (flushRafId !== null && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(flushRafId);
    }
    flushRafId = null;
    if (flushTimerId !== null) {
      clearTimeout(flushTimerId);
    }
    flushTimerId = null;
  };

  const flushPendingQuotes = () => {
    if (pendingQuotes.size === 0) return;
    const batch = pendingQuotes;
    pendingQuotes = new Map();
    const live = new Set(socket.subscribed());
    store.setState((s) => {
      const quotes = { ...s.quotes };
      let changed = false;
      for (const q of batch.values()) {
        if (!live.has(q.symbol)) continue; // 已退订（快照晚到）不复活
        const prev = quotes[q.symbol];
        if (prev && prev.ts > q.ts) continue; // 只保留最新
        quotes[q.symbol] = q;
        changed = true;
      }
      return changed ? { quotes } : s;
    });
  };

  const scheduleQuoteFlush = () => {
    if (flushRafId !== null || flushTimerId !== null) return;
    if (typeof requestAnimationFrame === "function") {
      flushRafId = requestAnimationFrame(() => {
        flushRafId = null;
        flushPendingQuotes();
      });
    } else {
      flushTimerId = setTimeout(() => {
        flushTimerId = null;
        flushPendingQuotes();
      }, FALLBACK_FLUSH_MS);
    }
  };

  const upsertQuotes = (list: QuotePush[]) => {
    if (list.length === 0) return;
    for (const q of list) {
      const prev = pendingQuotes.get(q.symbol);
      if (prev && prev.ts > q.ts) continue;
      pendingQuotes.set(q.symbol, q);
    }
    scheduleQuoteFlush();
  };

  const pruneUnsubscribedQuotes = (released: readonly string[]) => {
    if (released.length === 0) return;
    const live = new Set(socket.subscribed());
    for (const k of released) {
      if (!live.has(k)) pendingQuotes.delete(k);
    }
    store.setState((s) => {
      const stale = released.filter((k) => !live.has(k) && k in s.quotes);
      if (stale.length === 0) return s;
      const quotes = { ...s.quotes };
      for (const k of stale) delete quotes[k];
      return { quotes };
    });
  };

  const addAlerts = (list: AlertPush[]) => {
    if (list.length === 0) return;
    const now = Date.now();
    store.setState((s) => ({
      alerts: [...list.map((a) => ({ ...a, read: false, receivedAt: now })), ...s.alerts]
        .sort((a, b) => b.ts - a.ts)
        .slice(0, alertCap),
    }));
  };

  const refreshSnapshots = async (keys: readonly string[]) => {
    const byMarket = new Map<string, string[]>();
    for (const key of keys) {
      const { market, symbol } = splitSymbol(key);
      if (!market) continue;
      byMarket.set(market, [...(byMarket.get(market) ?? []), symbol]);
    }
    const jobs: Promise<void>[] = [];
    for (const [market, codes] of byMarket) {
      for (let i = 0; i < codes.length; i += WS_LIMITS.MAX_SNAPSHOT_SYMBOLS) {
        const chunk = codes.slice(i, i + WS_LIMITS.MAX_SNAPSHOT_SYMBOLS);
        jobs.push(api.snapshot(market, chunk).then((rows) => upsertQuotes(snapshotRowsToQuotes(market, chunk, rows))));
      }
    }
    await Promise.allSettled(jobs); // 快照只是校准，失败由 WS 推送自然恢复
  };

  const pullAlerts = async () => {
    if (pulling) return;
    pulling = true;
    try {
      let cursor = 0;
      for (let page = 0; page < PULL_MAX_PAGES; page++) {
        const { items, next_cursor } = await api.pullAlerts(cursor, PULL_PAGE_SIZE);
        const fresh: AlertPush[] = [];
        for (const r of items) {
          socket.ack(r.delivery_id); // 补拉到的都是未 ACK 投递：一律回执（经限速队列）
          if (deduper.claim(r.delivery_id)) fresh.push(alertRecordToPush(r));
        }
        addAlerts(fresh);
        if (items.length < PULL_PAGE_SIZE || next_cursor <= cursor) break;
        cursor = next_cursor;
      }
    } catch {
      // 补拉失败由下一次重连兜底；告警仍在服务端 72h 保留窗口内
    } finally {
      pulling = false;
    }
  };

  const mergedOptions: QuoteSocketOptions = { ...socketOptions };
  if (!mergedOptions.getTicket && typeof api.wsTicket === "function") {
    mergedOptions.getTicket = () => api.wsTicket().then((r) => r.ticket);
  }
  if (!mergedOptions.onAuthFailure && typeof api.wsTicket === "function") {
    // 重新换票会通过 ApiClient 单飞换发 access token；仅明确 401/40101 视为认证失败返回 null，
    // 网络断开/超时/5xx 抛回给 QuoteSocket 走普通退避重连，避免断网被误判 auth_expired
    mergedOptions.onAuthFailure = async () => {
      try {
        return (await api.wsTicket()).ticket;
      } catch (err) {
        if (err instanceof ApiError && isUnauthorized(err.status, err.code)) return null;
        throw err;
      }
    };
  }

  const socket = new QuoteSocket(
    wsUrl,
    {
      onStateChange: (connection) => {
        store.setState({ connection });
        if (connection === "open") {
          void refreshSnapshots(socket.subscribed());
          void pullAlerts();
        }
      },
      onQuotes: upsertQuotes,
      onAlerts: addAlerts,
      onRtt: (lastRttMs) => store.setState({ lastRttMs }),
      onResume: () => void refreshSnapshots(socket.subscribed()),
    },
    { ...mergedOptions, deduper },
  );

  return {
    store,
    start: () => socket.open(),
    stop: () => socket.close(),
    reset: () => {
      cancelQuoteFlush();
      pendingQuotes.clear();
      socket.reset();
      deduper.reset();
      store.setState({ connection: "closed", lastRttMs: null, quotes: {}, alerts: [] });
    },
    setToken: (token) => socket.setToken(token),
    refreshSnapshots: (keys) => refreshSnapshots(keys ?? socket.subscribed()),
    subscribe: (keys) => {
      const accepted = socket.subscribe(keys);
      if (accepted.length > 0 && socket.getState() === "open") {
        void refreshSnapshots(accepted);
      }
      return () => {
        socket.unsubscribe(accepted);
        pruneUnsubscribedQuotes(accepted);
      };
    },
    subscribeKline: (symbolKey, period, handler) => {
      if (!symbolKey) return () => {};
      const { channel, minutes } = resolveKlinePeriod(period);
      const accepted = socket.subscribe([symbolKey], [channel]);
      const offKline = socket.onKline((frame) => {
        if (frame.symbol === symbolKey && (minutes === null || frame.period === minutes)) {
          handler(frame);
        }
      });
      let disposed = false;
      return () => {
        if (disposed) return;
        disposed = true;
        offKline();
        socket.unsubscribe(accepted, [channel]);
        pruneUnsubscribedQuotes(accepted);
      };
    },
    markRead: (ids) => {
      const set = new Set(ids);
      store.setState((s) => ({ alerts: s.alerts.map((a) => (set.has(a.deliveryId) ? { ...a, read: true } : a)) }));
    },
    markAllRead: () => store.setState((s) => ({ alerts: s.alerts.map((a) => (a.read ? a : { ...a, read: true })) })),
  };
}

// ---- React 绑定 ----

/** 挂在应用根：登录态驱动建连/断连，token 换发后同步给 WS，登出清空实时数据。 */
export function useRealtimeConnection(realtime: Realtime, session: SessionStore) {
  const token = session((s) => s.accessToken);
  const loggedIn = token !== null;

  useEffect(() => {
    realtime.setToken(token);
  }, [realtime, token]);

  useEffect(() => {
    if (!loggedIn) {
      realtime.reset();
      return;
    }
    realtime.start();
    return () => realtime.stop();
  }, [realtime, loggedIn]);
}

/** 组件挂载期间订阅一组标的（键集合变化才重订阅）。 */
export function useQuoteSubscription(realtime: Realtime, keys: readonly string[]) {
  const signature = keys.join(",");
  // biome-ignore lint/correctness/useExhaustiveDependencies: 以 signature 代表 keys 内容，避免数组引用变化触发重订阅
  useEffect(() => realtime.subscribe(keys), [realtime, signature]);
}

/** 按键取行情（细粒度订阅：其它标的的 tick 不触发重渲染）。 */
export function useQuotes(realtime: Realtime, keys: readonly string[]): (QuotePush | undefined)[] {
  return realtime.store(useShallow((s) => keys.map((k) => s.quotes[k])));
}

export function useQuote(realtime: Realtime, key: string): QuotePush | undefined {
  return realtime.store((s) => s.quotes[key]);
}

export function useUnreadAlertCount(realtime: Realtime): number {
  return realtime.store((s) => s.alerts.reduce((n, a) => (a.read ? n : n + 1), 0));
}
