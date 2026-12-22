import type { AlertPush, QuotePush } from "@hq/shared";
import { WS_LIMITS } from "@hq/shared";
import { DeliveryDeduper } from "./dedupe";
import { ApiError } from "./envelope";
import type { ClientMsg, ErrorData, PongData, ServerMsg, SocketState, SubAckData, SysData } from "./wsTypes";

export interface QuoteSocketCallbacks {
  onQuotes?: (quotes: QuotePush[]) => void;
  /** 仅首次出现的告警（已按 deliveryId 去重） */
  onAlerts?: (alerts: AlertPush[]) => void;
  onSys?: (sys: SysData) => void;
  /** 服务端 error 帧（非法帧/越权订阅等，docs/11 §2.3） */
  onError?: (error: ErrorData) => void;
  /** 服务端订阅确认帧（sub_ack）：action/count 供 UI 校验订阅生效 */
  onSubAck?: (ack: SubAckData) => void;
  /** pong 计算得到的实时 RTT（毫秒）；连接重置时回调 null */
  onRtt?: (rttMs: number | null) => void;
  onStateChange?: (state: SocketState) => void;
  /** 页面从隐藏恢复可见并重新订阅后回调（调用方据此 REST 校准快照） */
  onResume?: () => void;
}

export interface QuoteSocketOptions {
  /** 与 REST 补拉共用的去重集合 */
  deduper?: DeliveryDeduper;
  createSocket?: (url: string) => WebSocket;
  document?: Pick<Document, "visibilityState" | "addEventListener" | "removeEventListener">;
  random?: () => number;
  /** 一次性 WS 票据获取（返回 404 时降级为原 token 模式） */
  getTicket?: () => Promise<string>;
  /**
   * 连续快速断线/认证帧后刷新 token 或重新换票：
   * - 返回 token 字符串：继续连接；
   * - 返回 null：确认认证失败，停止重连并切到 auth_expired；
   * - 抛出异常：网络/临时错误，不判 auth_expired，交由普通退避重连。
   */
  onAuthFailure?: () => Promise<string | null>;
  /**
   * 当前是否联网（默认读取 navigator.onLine）。断网期间的快速握手失败按普通断线退避重连，
   * 不触发 onAuthFailure / auth_expired。
   */
  isOnline?: () => boolean;
}

/** ACK 发送速率：上行帧上限的一半（超限服务端直接断连，docs/04 §7） */
const ACK_PER_SEC = Math.floor(WS_LIMITS.MAX_CLIENT_FRAMES_PER_SEC / 2);
const ACK_INTERVAL_MS = Math.ceil(1000 / ACK_PER_SEC);
/** 待确认 ACK 去重队列上限 */
const ACK_QUEUE_MAX = 500;
/** 订阅/退订合帧窗口：多组件同时挂载时合并上行帧，避免触发服务端 20 frames/s 限速 */
const SUB_FLUSH_MS = 50;
/** 服务端在 2s 内关闭视为疑似鉴权失败，连续 2 次触发换票/刷新 */
const AUTH_CLOSE_WINDOW_MS = 2000;
/** 超过 2.5 个心跳周期未收到任何合法服务端帧，判定半开僵尸连接 */
const RECV_STALE_MS = WS_LIMITS.HEARTBEAT_SEC * 1000 * 2.5;
/** 连续认证恢复上限：超过后停止自动重连并提示重新登录，避免 401 帧/快速断线紧循环 */
const MAX_AUTH_RECOVERIES = 3;
/** WebSocket.OPEN（不依赖全局 WebSocket，便于在非浏览器环境测试） */
const WS_OPEN = 1;

type AuthRecoveryTrigger = "rapid-close" | "error-frame";

function defaultIsOnline(): boolean {
  return typeof navigator === "undefined" || navigator.onLine !== false;
}

function isNotFound(err: unknown): boolean {
  return (
    (err instanceof ApiError && err.status === 404) ||
    (typeof err === "object" && err !== null && (err as { status?: number }).status === 404)
  );
}

function isAuthErrorFrame(err: ErrorData): boolean {
  if (err.code === 401 || (err.code >= 40100 && err.code < 40200)) return true;
  return /unauthori[sz]ed|invalid or expired ticket|invalid token|token (?:expired|invalid)/i.test(err.msg ?? "");
}

/**
 * 行情/告警 WebSocket 客户端，实现冻结协议（docs/04 §7）：
 * 1. 30s 心跳 ping，超过 2.5 个周期无任何服务端帧则主动关闭检测半开连接；
 * 2. 断线 1s 起指数退避（上限 60s）+ 随机抖动；sys/drain 立即重连到其它实例；
 * 3. 建连优先换取一次性 ws-ticket（`tk_...`），避免长效 JWT 进入 URL Query；
 * 4. 连续 2 次快速断线或认证错误帧触发 onAuthFailure 刷新；失败则停在 auth_expired；
 * 5. 订阅按标的引用计数，sub/unsub 50ms 合帧发送，重连后自动恢复全量订阅；
 * 6. 告警按 deliveryId 去重回调；每次收到（含重复）都 ACK —— ACK 队列基于 Set 去重且上限 500，
 *    经限速队列发送；close() 保留未发出的 ACK，仅显式 reset() 清空；
 * 7. 页面不可见 unsub 全部行情、仅保留告警通道；恢复可见后按当前订阅集重新订阅。
 */
export class QuoteSocket {
  private ws: WebSocket | null = null;
  private readonly url: string;
  private token: string | null = null;
  private readonly refs = new Map<string, number>();
  private readonly cb: QuoteSocketCallbacks;
  private readonly deduper: DeliveryDeduper;
  private readonly createSocket: (url: string) => WebSocket;
  private readonly doc?: QuoteSocketOptions["document"];
  private readonly random: () => number;
  private readonly getTicket?: () => Promise<string>;
  private readonly onAuthFailure?: () => Promise<string | null>;
  private readonly isOnline: () => boolean;
  private heartbeat?: ReturnType<typeof setInterval>;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private ackTimer?: ReturnType<typeof setInterval>;
  private subFlushTimer?: ReturnType<typeof setTimeout>;
  private readonly ackQueue = new Set<string>();
  private readonly syncedSymbols = new Set<string>();
  private attempt = 0;
  private closedByUser = true;
  private hidden = false;
  private state: SocketState = "closed";
  private lastRecvAt = 0;
  private connectStartedAt = 0;
  private rapidCloseCount = 0;
  private authRetries = 0;
  private authRecovering = false;
  private pendingToken: string | null = null;
  private connectSeq = 0;
  private lastRtt: number | null = null;

  constructor(url: string, cb: QuoteSocketCallbacks, options: QuoteSocketOptions = {}) {
    this.url = url.replace(/\/$/, "");
    this.cb = cb;
    this.deduper = options.deduper ?? new DeliveryDeduper();
    this.createSocket = options.createSocket ?? ((u) => new WebSocket(u));
    this.doc = options.document ?? (typeof document === "undefined" ? undefined : document);
    this.random = options.random ?? Math.random;
    this.getTicket = options.getTicket;
    this.onAuthFailure = options.onAuthFailure;
    this.isOnline = options.isOnline ?? defaultIsOnline;
  }

  /** 更新连接 token（换发后调用；下次重连生效，已建立的连接不受影响）。 */
  setToken(token: string | null) {
    this.token = token;
  }

  getState(): SocketState {
    return this.state;
  }

  /** 最近一次 ping/pong 测得的实时 RTT（毫秒），尚未收到 pong 时为 null。 */
  get lastRttMs(): number | null {
    return this.lastRtt;
  }

  getLastRttMs(): number | null {
    return this.lastRtt;
  }

  /** 当前订阅集（引用计数 > 0 的标的）。 */
  subscribed(): string[] {
    return [...this.refs.keys()];
  }

  open() {
    if (!this.closedByUser) return;
    this.closedByUser = false;
    this.authRecovering = false;
    this.authRetries = 0;
    this.rapidCloseCount = 0;
    this.hidden = this.doc?.visibilityState === "hidden";
    this.doc?.addEventListener("visibilitychange", this.onVisibility);
    this.connect();
  }

  close() {
    this.closedByUser = true;
    this.connectSeq++;
    this.pendingToken = null;
    this.doc?.removeEventListener("visibilitychange", this.onVisibility);
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    this.syncedSymbols.clear();
    ws?.close();
    // close 保留未发出的待确认 ACK，重连 onopen 后继续 pump；仅 reset() 显式清空
    this.setState("closed");
  }

  /** 登出/切换账号：关闭连接并清空待确认 ACK 队列与鉴权重连状态。 */
  reset() {
    this.close();
    this.ackQueue.clear();
    this.attempt = 0;
    this.rapidCloseCount = 0;
    this.authRetries = 0;
    this.lastRecvAt = 0;
    this.lastRtt = null;
    this.cb.onRtt?.(null);
  }

  /** 订阅标的（引用计数 +1；新增标的受单连接上限保护，超限丢弃）。返回实际生效的标的。 */
  subscribe(symbols: readonly string[]): string[] {
    const accepted: string[] = [];
    let added = false;
    for (const s of new Set(symbols)) {
      const n = this.refs.get(s) ?? 0;
      if (n === 0 && this.refs.size >= WS_LIMITS.MAX_SUBS_PER_CONN) continue;
      this.refs.set(s, n + 1);
      accepted.push(s);
      if (n === 0) added = true;
    }
    if (added) this.scheduleSubscriptionSync();
    return accepted;
  }

  /** 取消订阅（引用计数 -1；归零才真正 unsub，50ms 内合并发送）。 */
  unsubscribe(symbols: readonly string[]) {
    let removed = false;
    for (const s of new Set(symbols)) {
      const n = this.refs.get(s);
      if (!n) continue;
      if (n === 1) {
        this.refs.delete(s);
        removed = true;
      } else {
        this.refs.set(s, n - 1);
      }
    }
    if (removed) this.scheduleSubscriptionSync();
  }

  /** 排队 ACK（REST 补拉到的投递也经 WS 回执，复用同一限速队列）。 */
  ack(deliveryId: string) {
    if (this.ackQueue.has(deliveryId)) return;
    if (this.ackQueue.size >= ACK_QUEUE_MAX) {
      const oldest = this.ackQueue.values().next().value;
      if (oldest !== undefined) this.ackQueue.delete(oldest);
    }
    this.ackQueue.add(deliveryId);
    this.pumpAcks();
  }

  private connect() {
    if (this.closedByUser) return;
    this.connectSeq++;
    const seq = this.connectSeq;
    if (this.pendingToken) {
      const ticket = this.pendingToken;
      this.pendingToken = null;
      this.openSocket(ticket);
      return;
    }
    if (!this.getTicket) {
      this.openSocket(this.token);
      return;
    }
    this.setState("connecting");
    void this.resolveTicket(seq);
  }

  private async resolveTicket(seq: number) {
    try {
      let ticket: string | null = null;
      try {
        ticket = await this.getTicket!();
      } catch (err) {
        if (!isNotFound(err)) throw err;
        ticket = null; // 仅 404（后端尚未提供票据接口）降级原 token 模式
      }
      if (this.closedByUser || seq !== this.connectSeq) return;
      this.openSocket(ticket || this.token);
    } catch {
      if (this.closedByUser || seq !== this.connectSeq) return;
      this.setState("closed");
      this.scheduleReconnect();
    }
  }

  private openSocket(authToken: string | null) {
    if (this.closedByUser) return;
    const u = new URL(this.url);
    if (authToken) u.searchParams.set("token", authToken);
    this.syncedSymbols.clear();
    this.connectStartedAt = Date.now();
    this.setState("connecting");
    const ws = this.createSocket(u.toString());
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.attempt = 0;
      this.lastRecvAt = Date.now();
      this.sendSubscriptions();
      this.heartbeat = setInterval(() => this.heartbeatTick(), WS_LIMITS.HEARTBEAT_SEC * 1000);
      this.setState("open");
      this.pumpAcks();
    };

    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      this.handleMessage(ev.data);
    };

    ws.onclose = () => {
      if (this.ws !== ws) return; // 已被替换/主动关闭/鉴权恢复中的旧连接
      this.ws = null;
      this.clearTimers();
      this.syncedSymbols.clear();
      if (this.closedByUser) return;
      if (this.authRecovering) return;
      const rapid = Date.now() - this.connectStartedAt < AUTH_CLOSE_WINDOW_MS;
      // 断网（浏览器离线）导致的快速失败按普通网络断线退避重连，不误判认证失败
      if (rapid && !this.isOnline()) {
        this.rapidCloseCount = 0;
        this.setState("closed");
        this.scheduleReconnect();
        return;
      }
      this.rapidCloseCount = rapid ? this.rapidCloseCount + 1 : 0;
      if (this.rapidCloseCount >= 2) {
        this.beginAuthRecovery("rapid-close");
        return;
      }
      this.setState("closed");
      this.scheduleReconnect();
    };

    ws.onerror = () => ws.close();
  }

  private heartbeatTick() {
    this.send({ type: "ping", data: { client_ts: Date.now() } });
    if (Date.now() - this.lastRecvAt > RECV_STALE_MS) {
      // 半开连接：服务端未响应任何帧，主动关闭触发退避重连
      this.ws?.close();
    }
  }

  private handleMessage(data: unknown) {
    let msg: ServerMsg;
    try {
      msg = JSON.parse(String(data)) as ServerMsg;
    } catch {
      return;
    }
    this.lastRecvAt = Date.now(); // 任意合法服务端帧（pong/quote/kline/alert/sys/error/sub_ack）刷新存活时间
    switch (msg.type) {
      case "pong": {
        this.authRetries = 0;
        const data = (msg.data ?? {}) as PongData;
        if (typeof data.client_ts === "number" && Number.isFinite(data.client_ts)) {
          const rtt = Math.max(0, Date.now() - data.client_ts);
          this.lastRtt = rtt;
          this.cb.onRtt?.(rtt);
        }
        break;
      }
      case "kline":
        this.authRetries = 0;
        break;
      case "sub_ack": {
        this.authRetries = 0;
        const ack = (msg.data ?? {}) as SubAckData;
        if (typeof ack.action === "string" && typeof ack.count === "number") this.cb.onSubAck?.(ack);
        break;
      }
      case "quote":
        this.authRetries = 0;
        if (Array.isArray(msg.data)) this.cb.onQuotes?.(msg.data as QuotePush[]);
        break;
      case "alert": {
        this.authRetries = 0;
        const a = msg.data as AlertPush | undefined;
        if (!a?.deliveryId) break;
        this.ack(a.deliveryId);
        if (this.deduper.claim(a.deliveryId)) this.cb.onAlerts?.([a]);
        break;
      }
      case "sys": {
        this.authRetries = 0;
        const sys = (msg.data ?? {}) as SysData;
        if (sys.code === "drain") {
          // 实例缩容：关闭当前连接，onclose 按 attempt=0 立即退避重连到其它实例
          this.attempt = 0;
          this.rapidCloseCount = 0;
          this.ws?.close();
        } else {
          this.cb.onSys?.(sys);
        }
        break;
      }
      case "error": {
        const err = (msg.data ?? { code: 0, msg: "" }) as ErrorData;
        this.cb.onError?.(err);
        if (isAuthErrorFrame(err)) this.beginAuthRecovery("error-frame");
        break;
      }
      default:
        break;
    }
  }

  private beginAuthRecovery(trigger: AuthRecoveryTrigger) {
    if (this.authRecovering || this.closedByUser) return;
    this.authRetries++;
    if (this.authRetries > MAX_AUTH_RECOVERIES) {
      this.stopForAuthExpired();
      return;
    }
    this.authRecovering = true;
    const ws = this.ws;
    this.ws = null; // 摘除旧连接，onclose 不再触发普通重连
    this.clearTimers();
    this.syncedSymbols.clear();
    ws?.close();
    void this.finishAuthRecovery(trigger);
  }

  private async finishAuthRecovery(trigger: AuthRecoveryTrigger) {
    let next: string | null = null;
    let transientFailure = false;
    try {
      next = this.onAuthFailure ? await this.onAuthFailure() : null;
    } catch {
      // 网络异常/超时不等于认证失败：不进入 auth_expired，回退普通退避重连
      transientFailure = true;
    }
    if (this.closedByUser) {
      this.authRecovering = false;
      return;
    }
    this.authRecovering = false;
    if (transientFailure) {
      this.authRetries = Math.max(0, this.authRetries - 1);
      this.rapidCloseCount = 0;
      this.setState("closed");
      this.scheduleReconnect();
      return;
    }
    if (next) {
      this.rapidCloseCount = 0;
      if (trigger === "rapid-close" && this.authRetries <= 1) {
        this.attempt = 0;
        if (!this.getTicket) this.token = next;
        this.pendingToken = next;
        this.connect();
        return;
      }
      // 认证错误帧或连续多次认证恢复：指数退避重连，避免持续 401 帧造成 0ms 紧循环
      if (!this.getTicket) this.token = next;
      this.pendingToken = next;
      this.setState("closed");
      this.attempt = Math.max(this.attempt, this.authRetries);
      this.scheduleReconnect();
      return;
    }
    // 刷新/换票明确失败：停止重连死循环并提示重新登录
    this.stopForAuthExpired();
  }

  private stopForAuthExpired() {
    this.authRecovering = false;
    this.closedByUser = true;
    this.connectSeq++;
    this.doc?.removeEventListener("visibilitychange", this.onVisibility);
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    ws?.close();
    this.syncedSymbols.clear();
    this.setState("auth_expired");
  }

  private scheduleReconnect() {
    const base = Math.min(WS_LIMITS.RECONNECT_MIN_MS * 2 ** this.attempt, WS_LIMITS.RECONNECT_MAX_MS);
    const delay = base / 2 + this.random() * (base / 2); // 随机抖动
    this.attempt++;
    this.retryTimer = setTimeout(() => this.connect(), delay);
  }

  private scheduleSubscriptionSync() {
    if (this.closedByUser || !this.isOpen()) return;
    if (this.subFlushTimer) return;
    this.subFlushTimer = setTimeout(() => {
      this.subFlushTimer = undefined;
      this.flushSubscriptionSync();
    }, SUB_FLUSH_MS);
  }

  /** 将本地引用计数状态与已同步给服务端的状态做差量合帧：一次最多发送一帧 unsub + 一帧 sub。 */
  private flushSubscriptionSync() {
    if (!this.isOpen()) return;
    const desired = this.hidden ? [] : [...this.refs.keys()];
    const desiredSet = new Set(desired);
    const removed = [...this.syncedSymbols].filter((s) => !desiredSet.has(s));
    const added = desired.filter((s) => !this.syncedSymbols.has(s));
    if (removed.length > 0) {
      this.send({ type: "unsub", symbols: removed });
      for (const s of removed) this.syncedSymbols.delete(s);
    }
    if (added.length > 0) {
      this.send({ type: "sub", symbols: added });
      for (const s of added) this.syncedSymbols.add(s);
    }
  }

  private sendSubscriptions() {
    this.clearSubFlushTimer();
    if (this.hidden || this.refs.size === 0) return;
    const symbols = [...this.refs.keys()];
    this.send({ type: "sub", symbols });
    for (const s of symbols) this.syncedSymbols.add(s);
  }

  /**
   * 限速发送 ACK：发出一帧后定时器至少再存活一个间隔，队列空的那次 tick 才停，
   * 因此任意两帧 ACK 间隔 ≥ ACK_INTERVAL_MS。断线时队列保留，重连 onopen 后继续。
   */
  private pumpAcks() {
    if (this.ackTimer || this.ackQueue.size === 0 || !this.isOpen()) return;
    const tick = () => {
      const first = this.isOpen() ? this.ackQueue.values().next() : undefined;
      if (first?.done !== false) {
        clearInterval(this.ackTimer);
        this.ackTimer = undefined;
        return;
      }
      const id = first.value;
      this.ackQueue.delete(id);
      this.send({ type: "ack", deliveryId: id });
    };
    tick();
    this.ackTimer = setInterval(tick, ACK_INTERVAL_MS);
  }

  private onVisibility = () => {
    if (this.closedByUser || !this.doc) return;
    if (this.doc.visibilityState === "hidden") {
      if (this.hidden) return;
      this.hidden = true;
      // docs/04 §7-4：页面不可见仅保留 alert 通道
      this.clearSubFlushTimer();
      this.flushSubscriptionSync();
    } else if (this.hidden) {
      this.hidden = false;
      this.sendSubscriptions();
      if (this.isOpen()) this.cb.onResume?.();
    }
  };

  private isOpen(): boolean {
    return this.ws?.readyState === WS_OPEN;
  }

  private send(msg: ClientMsg) {
    if (this.isOpen()) this.ws?.send(JSON.stringify(msg));
  }

  private setState(s: SocketState) {
    if (this.state === s) return;
    this.state = s;
    this.cb.onStateChange?.(s);
  }

  private clearSubFlushTimer() {
    clearTimeout(this.subFlushTimer);
    this.subFlushTimer = undefined;
  }

  private clearTimers() {
    clearInterval(this.heartbeat);
    clearTimeout(this.retryTimer);
    clearInterval(this.ackTimer);
    this.clearSubFlushTimer();
    this.heartbeat = undefined;
    this.retryTimer = undefined;
    this.ackTimer = undefined;
  }
}
