// 行情/K 线/告警 WebSocket 客户端（docs/architecture/03-data-and-contracts.md §7）。
import type { AlertPush, QuotePush } from "@hq/shared";
import { WS_LIMITS } from "@hq/shared";
import { DeliveryDeduper } from "../dedupe";
import type { ClientMsg, ErrorData, KlinePush, SocketState, SubAckData, SysData } from "../wsTypes";
import { AckQueue } from "./ack-queue";
import { AuthRecovery, type AuthRecoveryTrigger } from "./auth-recovery";
import { dispatchServerFrame } from "./frame-dispatch";
import { SubscriptionSync } from "./subscription-sync";

export interface QuoteSocketCallbacks {
  onQuotes?: (quotes: QuotePush[]) => void;
  /** 周期 K 线闭合推送（wsproto.KlinePush） */
  onKline?: (kline: KlinePush) => void;
  /** 仅首次出现的告警（已按 deliveryId 去重） */
  onAlerts?: (alerts: AlertPush[]) => void;
  onSys?: (sys: SysData) => void;
  /** 服务端 error 帧（非法帧/越权订阅等，docs/architecture/05-security-and-api.md §2.3） */
  onError?: (error: ErrorData) => void;
  /** 服务端订阅确认帧（sub_ack）：action/count 供 UI 校验订阅生效 */
  onSubAck?: (ack: SubAckData) => void;
  /** pong 计算得到的实时 RTT（毫秒）；连接关闭/重置时回调 null */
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
  /** 一次性 WS 票据获取（失败时不降级为裸 JWT，走退避重连） */
  getTicket?: () => Promise<string>;
  /**
   * 连续快速断线/认证帧后刷新 token 或重新换票：
   * - 返回 token 字符串：继续连接；
   * - 返回 null：确认认证失败，停止重连并切到 auth_expired；
   * - 抛出异常：网络/临时错误，不判 auth_expired，交由普通退避重连。
   */
  onAuthFailure?: () => Promise<string | null>;
  /** 当前是否联网（默认读取 navigator.onLine）。断网期间按普通断线退避重连，不触发 auth_expired。 */
  isOnline?: () => boolean;
}

/** 超过 2.5 个心跳周期未收到任何合法服务端帧，判定半开僵尸连接 */
const RECV_STALE_MS = WS_LIMITS.HEARTBEAT_SEC * 1000 * 2.5;
/** WebSocket.OPEN（不依赖全局 WebSocket，便于在非浏览器环境测试） */
const WS_OPEN = 1;

function defaultIsOnline(): boolean {
  return typeof navigator === "undefined" || navigator.onLine !== false;
}

/**
 * 行情/K 线/告警 WebSocket 客户端（docs/architecture/03-data-and-contracts.md §7）：
 * 1. 30s 心跳 ping + 2.5 周期半开检测；
 * 2. 断线 1s~60s 指数退避 + 抖动；sys/drain 立即切实例重连；
 * 3. 建连优先换取一次性 ws-ticket，绝不将长效 JWT 降级泄漏到 URL Query；
 * 4. 委托 AckQueue / SubscriptionSync / AuthRecovery / dispatchServerFrame 处理各子职责。
 */
export class QuoteSocket {
  private ws: WebSocket | null = null;
  private readonly url: string;
  private token: string | null = null;
  private readonly cb: QuoteSocketCallbacks;
  private readonly deduper: DeliveryDeduper;
  private readonly createSocket: (url: string) => WebSocket;
  private readonly doc?: QuoteSocketOptions["document"];
  private readonly random: () => number;
  private readonly getTicket?: () => Promise<string>;
  private readonly onAuthFailure?: () => Promise<string | null>;
  private readonly isOnline: () => boolean;
  private readonly acks: AckQueue;
  private readonly subs: SubscriptionSync;
  private readonly auth = new AuthRecovery();
  private readonly klineListeners = new Set<(kline: KlinePush) => void>();
  private heartbeat?: ReturnType<typeof setInterval>;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private attempt = 0;
  private closedByUser = true;
  private state: SocketState = "closed";
  private lastRecvAt = 0;
  private connectStartedAt = 0;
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
    this.acks = new AckQueue({
      isOpen: () => this.isOpen(),
      sendAck: (deliveryId) => this.send({ type: "ack", deliveryId }),
    });
    this.subs = new SubscriptionSync({
      isOpen: () => this.isOpen(),
      isActive: () => !this.closedByUser,
      send: (msg) => this.send(msg),
    });
  }

  /** 更新连接 token（换发后调用；下次重连生效，已建立的连接不受影响）。 */
  setToken(token: string | null): void {
    this.token = token;
  }

  getState(): SocketState {
    return this.state;
  }

  /** 最近一次 ping/pong 测得的实时 RTT（毫秒），未收到 pong 或连接关闭时为 null。 */
  get lastRttMs(): number | null {
    return this.lastRtt;
  }

  /** 当前订阅集（引用计数 > 0 的标的）。 */
  subscribed(): string[] {
    return this.subs.subscribed();
  }

  /** 当前订阅中的扩展通道（如 kline@1m）。 */
  subscribedChannels(): string[] {
    return this.subs.subscribedChannels();
  }

  open(): void {
    if (!this.closedByUser) return;
    this.closedByUser = false;
    this.auth.resetAll();
    this.subs.setHidden(this.doc?.visibilityState === "hidden");
    this.doc?.addEventListener("visibilitychange", this.onVisibility);
    this.connect();
  }

  close(): void {
    this.closedByUser = true;
    this.connectSeq++;
    this.pendingToken = null;
    this.doc?.removeEventListener("visibilitychange", this.onVisibility);
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    this.subs.clearSynced();
    ws?.close();
    this.clearRtt();
    // close 保留未发出的待确认 ACK，重连 onopen 后继续 pump；仅 reset() 显式清空
    this.setState("closed");
  }

  /** 登出/切换账号：关闭连接并清空待确认 ACK 队列与鉴权重连状态。 */
  reset(): void {
    this.close();
    this.acks.clear();
    this.attempt = 0;
    this.auth.resetAll();
    this.lastRecvAt = 0;
    this.clearRtt();
  }

  subscribe(symbols: readonly string[], channels?: readonly string[]): string[] {
    return this.subs.subscribe(symbols, channels);
  }

  unsubscribe(symbols: readonly string[], channels?: readonly string[]): void {
    this.subs.unsubscribe(symbols, channels);
  }

  /** 注册 K 线闭合帧监听器（与构造回调 onKline 并存），返回取消监听函数。 */
  onKline(listener: (kline: KlinePush) => void): () => void {
    this.klineListeners.add(listener);
    return () => {
      this.klineListeners.delete(listener);
    };
  }

  /** 排队 ACK（REST 补拉到的投递也经 WS 回执，复用同一限速队列）。 */
  ack(deliveryId: string): void {
    this.acks.enqueue(deliveryId);
  }

  private connect(): void {
    if (this.closedByUser) return;
    this.connectSeq++;
    const seq = this.connectSeq;
    if (this.pendingToken) {
      const ticket = this.pendingToken;
      this.pendingToken = null;
      this.openSocket(ticket);
      return;
    }
    const fetchTicket = this.getTicket;
    if (!fetchTicket) {
      this.openSocket(this.token);
      return;
    }
    this.setState("connecting");
    void this.resolveTicket(seq, fetchTicket);
  }

  private async resolveTicket(seq: number, fetchTicket: () => Promise<string>): Promise<void> {
    try {
      const ticket = await fetchTicket();
      if (this.closedByUser || seq !== this.connectSeq) return;
      if (!ticket) throw new Error("empty ws ticket");
      this.openSocket(ticket);
    } catch {
      if (this.closedByUser || seq !== this.connectSeq) return;
      this.setState("closed");
      this.scheduleReconnect();
    }
  }

  private openSocket(authToken: string | null): void {
    if (this.closedByUser) return;
    const u = new URL(this.url);
    if (authToken) u.searchParams.set("token", authToken);
    this.subs.clearSynced();
    this.connectStartedAt = Date.now();
    this.setState("connecting");
    const ws = this.createSocket(u.toString());
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.attempt = 0;
      this.lastRecvAt = Date.now();
      this.subs.sendFull();
      this.heartbeat = setInterval(() => this.heartbeatTick(), WS_LIMITS.HEARTBEAT_SEC * 1000);
      this.setState("open");
      this.acks.pump();
    };

    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      dispatchServerFrame(ev.data, {
        cb: this.cb,
        deduper: this.deduper,
        onAlive: () => {
          this.lastRecvAt = Date.now();
        },
        onHealthyFrame: () => this.auth.resetRetries(),
        onRttSample: (rtt) => {
          this.lastRtt = rtt;
          this.cb.onRtt?.(rtt);
        },
        onAckAlert: (id) => this.ack(id),
        onKline: (kline) => this.emitKline(kline),
        onDrain: () => {
          this.attempt = 0;
          this.auth.resetRapidClose();
          this.ws?.close();
        },
        onAuthErrorFrame: () => void this.runAuthRecovery("error-frame"),
      });
    };

    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.clearTimers();
      this.subs.clearSynced();
      this.clearRtt();
      if (this.closedByUser || this.auth.isRecovering) return;
      if (this.auth.recordClose(Date.now() - this.connectStartedAt, this.isOnline())) {
        void this.runAuthRecovery("rapid-close");
        return;
      }
      this.setState("closed");
      this.scheduleReconnect();
    };

    ws.onerror = () => ws.close();
  }

  private heartbeatTick(): void {
    this.send({ type: "ping", data: { client_ts: Date.now() } });
    if (Date.now() - this.lastRecvAt > RECV_STALE_MS) {
      this.ws?.close();
    }
  }

  private async runAuthRecovery(trigger: AuthRecoveryTrigger): Promise<void> {
    if (this.auth.isRecovering || this.closedByUser) return;
    const ws = this.ws;
    this.ws = null;
    this.clearTimers();
    this.subs.clearSynced();
    ws?.close();
    this.clearRtt();

    const outcome = await this.auth.recover(trigger, this.onAuthFailure, () => this.closedByUser);
    switch (outcome.kind) {
      case "cancelled":
        return;
      case "transient":
        this.setState("closed");
        this.scheduleReconnect();
        return;
      case "reconnect_now":
        this.attempt = 0;
        if (!this.getTicket) this.token = outcome.token;
        this.pendingToken = outcome.token;
        this.connect();
        return;
      case "reconnect_backoff":
        if (!this.getTicket) this.token = outcome.token;
        this.pendingToken = outcome.token;
        this.setState("closed");
        this.attempt = Math.max(this.attempt, outcome.minAttempt);
        this.scheduleReconnect();
        return;
      case "expired":
        this.stopForAuthExpired();
        return;
    }
  }

  private stopForAuthExpired(): void {
    this.auth.resetAll();
    this.closedByUser = true;
    this.connectSeq++;
    this.doc?.removeEventListener("visibilitychange", this.onVisibility);
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    ws?.close();
    this.subs.clearSynced();
    this.clearRtt();
    this.setState("auth_expired");
  }

  private scheduleReconnect(): void {
    const base = Math.min(WS_LIMITS.RECONNECT_MIN_MS * 2 ** this.attempt, WS_LIMITS.RECONNECT_MAX_MS);
    const delay = base / 2 + this.random() * (base / 2);
    this.attempt++;
    this.retryTimer = setTimeout(() => this.connect(), delay);
  }

  private onVisibility = (): void => {
    if (this.closedByUser || !this.doc) return;
    if (this.doc.visibilityState === "hidden") {
      if (this.subs.isHidden()) return;
      this.subs.setHidden(true);
      this.subs.clearFlushTimer();
      this.subs.flushDiff();
    } else if (this.subs.isHidden()) {
      this.subs.setHidden(false);
      this.subs.sendFull();
      if (this.isOpen()) this.cb.onResume?.();
    }
  };

  private emitKline(kline: KlinePush): void {
    this.cb.onKline?.(kline);
    for (const listener of this.klineListeners) listener(kline);
  }

  private isOpen(): boolean {
    return this.ws?.readyState === WS_OPEN;
  }

  private send(msg: ClientMsg): void {
    if (this.isOpen()) this.ws?.send(JSON.stringify(msg));
  }

  private clearRtt(): void {
    this.lastRtt = null;
    this.cb.onRtt?.(null);
  }

  private setState(s: SocketState): void {
    if (this.state === s) return;
    this.state = s;
    this.cb.onStateChange?.(s);
  }

  private clearTimers(): void {
    clearInterval(this.heartbeat);
    clearTimeout(this.retryTimer);
    this.acks.stop();
    this.subs.clearFlushTimer();
    this.heartbeat = undefined;
    this.retryTimer = undefined;
  }
}
