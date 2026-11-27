import type { AlertPush, QuotePush } from "@hq/shared";
import { WS_LIMITS } from "@hq/shared";
import { DeliveryDeduper } from "./dedupe";
import type { ClientMsg, ServerMsg, SocketState, SysData } from "./wsTypes";

export interface QuoteSocketCallbacks {
  onQuotes?: (quotes: QuotePush[]) => void;
  /** 仅首次出现的告警（已按 deliveryId 去重） */
  onAlerts?: (alerts: AlertPush[]) => void;
  onSys?: (sys: SysData) => void;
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
}

/** ACK 发送速率：上行帧上限的一半（超限服务端直接断连，docs/04 §7） */
const ACK_PER_SEC = Math.floor(WS_LIMITS.MAX_CLIENT_FRAMES_PER_SEC / 2);
const ACK_INTERVAL_MS = Math.ceil(1000 / ACK_PER_SEC);
/** WebSocket.OPEN（不依赖全局 WebSocket，便于在非浏览器环境测试） */
const WS_OPEN = 1;

/**
 * 行情/告警 WebSocket 客户端，实现冻结协议（docs/04 §7）：
 * 1. 30s 心跳 ping；
 * 2. 断线 1s 起指数退避（上限 60s）+ 随机抖动；sys/drain 立即重连到其它实例；
 * 3. 订阅按标的引用计数（多页面共享同一标的互不干扰），重连后自动恢复全量订阅；
 * 4. 告警按 deliveryId 去重回调；每次收到（含重复）都 ACK——重发意味着上次 ACK 可能丢失；
 *    ACK 经队列限速发送，避免告警突发触发服务端帧速率断连；
 * 5. 页面不可见 unsub 全部行情、仅保留告警通道；恢复可见后按当前订阅集重新订阅。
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
  private heartbeat?: ReturnType<typeof setInterval>;
  private retryTimer?: ReturnType<typeof setTimeout>;
  private ackTimer?: ReturnType<typeof setInterval>;
  private readonly ackQueue: string[] = [];
  private attempt = 0;
  private closedByUser = true;
  private hidden = false;
  private state: SocketState = "closed";

  constructor(url: string, cb: QuoteSocketCallbacks, options: QuoteSocketOptions = {}) {
    this.url = url.replace(/\/$/, "");
    this.cb = cb;
    this.deduper = options.deduper ?? new DeliveryDeduper();
    this.createSocket = options.createSocket ?? ((u) => new WebSocket(u));
    this.doc = options.document ?? (typeof document === "undefined" ? undefined : document);
    this.random = options.random ?? Math.random;
  }

  /** 更新连接 token（换发后调用；下次重连生效，已建立的连接不受影响）。 */
  setToken(token: string | null) {
    this.token = token;
  }

  getState(): SocketState {
    return this.state;
  }

  /** 当前订阅集（引用计数 > 0 的标的）。 */
  subscribed(): string[] {
    return [...this.refs.keys()];
  }

  open() {
    if (!this.closedByUser) return;
    this.closedByUser = false;
    this.hidden = this.doc?.visibilityState === "hidden";
    this.doc?.addEventListener("visibilitychange", this.onVisibility);
    this.connect();
  }

  close() {
    this.closedByUser = true;
    this.doc?.removeEventListener("visibilitychange", this.onVisibility);
    this.clearTimers();
    const ws = this.ws;
    this.ws = null;
    ws?.close();
    this.ackQueue.length = 0;
    this.setState("closed");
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
    if (added) this.sendSubscriptions(); // 发全量，服务端幂等合并
    return accepted;
  }

  /** 取消订阅（引用计数 -1；归零才真正 unsub）。 */
  unsubscribe(symbols: readonly string[]) {
    const removed: string[] = [];
    for (const s of new Set(symbols)) {
      const n = this.refs.get(s);
      if (!n) continue;
      if (n === 1) {
        this.refs.delete(s);
        removed.push(s);
      } else {
        this.refs.set(s, n - 1);
      }
    }
    if (removed.length > 0 && !this.hidden) this.send({ type: "unsub", symbols: removed });
  }

  /** 排队 ACK（REST 补拉到的投递也经 WS 回执，复用同一限速队列）。 */
  ack(deliveryId: string) {
    this.ackQueue.push(deliveryId);
    this.pumpAcks();
  }

  private connect() {
    if (this.closedByUser) return;
    const u = new URL(this.url);
    if (this.token) u.searchParams.set("token", this.token);
    this.setState("connecting");
    const ws = this.createSocket(u.toString());
    this.ws = ws;

    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.attempt = 0;
      this.sendSubscriptions();
      this.heartbeat = setInterval(() => this.send({ type: "ping" }), WS_LIMITS.HEARTBEAT_SEC * 1000);
      this.setState("open");
      this.pumpAcks();
    };

    ws.onmessage = (ev) => {
      if (this.ws !== ws) return;
      this.handleMessage(ev.data);
    };

    ws.onclose = () => {
      if (this.ws !== ws) return; // 已被替换/主动关闭的旧连接
      this.ws = null;
      this.clearTimers();
      if (this.closedByUser) return;
      this.setState("closed");
      this.scheduleReconnect();
    };

    ws.onerror = () => ws.close();
  }

  private handleMessage(data: unknown) {
    let msg: ServerMsg;
    try {
      msg = JSON.parse(String(data)) as ServerMsg;
    } catch {
      return;
    }
    switch (msg.type) {
      case "quote":
        if (Array.isArray(msg.data)) this.cb.onQuotes?.(msg.data as QuotePush[]);
        break;
      case "alert": {
        const a = msg.data as AlertPush | undefined;
        if (!a?.deliveryId) break;
        this.ack(a.deliveryId);
        if (this.deduper.claim(a.deliveryId)) this.cb.onAlerts?.([a]);
        break;
      }
      case "sys": {
        const sys = (msg.data ?? {}) as SysData;
        if (sys.code === "drain") {
          // 实例缩容：关闭当前连接，onclose 按 attempt=0 立即退避重连到其它实例
          this.attempt = 0;
          this.ws?.close();
        } else {
          this.cb.onSys?.(sys);
        }
        break;
      }
      default:
        break;
    }
  }

  private scheduleReconnect() {
    const base = Math.min(WS_LIMITS.RECONNECT_MIN_MS * 2 ** this.attempt, WS_LIMITS.RECONNECT_MAX_MS);
    const delay = base / 2 + this.random() * (base / 2); // 随机抖动
    this.attempt++;
    this.retryTimer = setTimeout(() => this.connect(), delay);
  }

  private sendSubscriptions() {
    if (this.hidden || this.refs.size === 0) return;
    this.send({ type: "sub", symbols: [...this.refs.keys()] });
  }

  /**
   * 限速发送 ACK：发出一帧后定时器至少再存活一个间隔，队列空的那次 tick 才停，
   * 因此任意两帧 ACK 间隔 ≥ ACK_INTERVAL_MS。断线时队列保留，重连 onopen 后继续。
   */
  private pumpAcks() {
    if (this.ackTimer || this.ackQueue.length === 0 || !this.isOpen()) return;
    const tick = () => {
      const id = this.isOpen() ? this.ackQueue.shift() : undefined;
      if (id === undefined) {
        clearInterval(this.ackTimer);
        this.ackTimer = undefined;
        return;
      }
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
      if (this.refs.size > 0) this.send({ type: "unsub", symbols: [...this.refs.keys()] });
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

  private clearTimers() {
    clearInterval(this.heartbeat);
    clearTimeout(this.retryTimer);
    clearInterval(this.ackTimer);
    this.heartbeat = undefined;
    this.retryTimer = undefined;
    this.ackTimer = undefined;
  }
}
