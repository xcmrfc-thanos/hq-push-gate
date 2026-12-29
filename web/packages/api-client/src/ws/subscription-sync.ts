// WS 订阅引用计数与 50ms 合帧差量同步（支持页面可见性暂停/恢复）。
import { WS_LIMITS } from "@hq/shared";
import type { ClientMsg } from "../wsTypes";

/** 订阅/退订合帧窗口：多组件同时挂载时合并上行帧，避免触发服务端 20 frames/s 限速 */
const SUB_FLUSH_MS = 50;

export interface SubscriptionTransport {
  isOpen(): boolean;
  isActive(): boolean;
  send(msg: ClientMsg): void;
}

export class SubscriptionSync {
  private readonly refs = new Map<string, number>();
  private readonly synced = new Set<string>();
  private readonly channelRefs = new Map<string, number>();
  private readonly syncedChannels = new Set<string>();
  private flushTimer?: ReturnType<typeof setTimeout>;
  private hidden = false;
  private readonly transport: SubscriptionTransport;

  constructor(transport: SubscriptionTransport) {
    this.transport = transport;
  }

  subscribed(): string[] {
    return [...this.refs.keys()];
  }

  subscribedChannels(): string[] {
    return [...this.channelRefs.keys()];
  }

  isHidden(): boolean {
    return this.hidden;
  }

  setHidden(hidden: boolean): void {
    this.hidden = hidden;
  }

  /** 订阅标的与可选通道（均按引用计数 +1；新增标的受单连接上限保护，超限丢弃）。返回实际生效的标的。 */
  subscribe(symbols: readonly string[], channels?: readonly string[]): string[] {
    const accepted: string[] = [];
    let added = false;
    for (const s of new Set(symbols)) {
      const n = this.refs.get(s) ?? 0;
      if (n === 0 && this.refs.size >= WS_LIMITS.MAX_SUBS_PER_CONN) continue;
      this.refs.set(s, n + 1);
      accepted.push(s);
      if (n === 0) added = true;
    }
    if (channels) {
      for (const ch of new Set(channels)) {
        if (!ch) continue;
        const n = this.channelRefs.get(ch) ?? 0;
        this.channelRefs.set(ch, n + 1);
        if (n === 0) added = true;
      }
    }
    if (added) this.scheduleFlush();
    return accepted;
  }

  /** 取消订阅标的与可选通道（引用计数 -1；归零才真正 unsub，50ms 内合并发送）。 */
  unsubscribe(symbols: readonly string[], channels?: readonly string[]): void {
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
    if (channels) {
      for (const ch of new Set(channels)) {
        if (!ch) continue;
        const n = this.channelRefs.get(ch);
        if (!n) continue;
        if (n === 1) {
          this.channelRefs.delete(ch);
          removed = true;
        } else {
          this.channelRefs.set(ch, n - 1);
        }
      }
    }
    if (removed) this.scheduleFlush();
  }

  /** 连接建立或恢复可见时立即全量下发当前订阅集（仅在非空时附带 symbols / channels）。 */
  sendFull(): void {
    this.clearFlushTimer();
    if (this.hidden || (this.refs.size === 0 && this.channelRefs.size === 0)) return;
    const symbols = [...this.refs.keys()];
    const channels = [...this.channelRefs.keys()];
    const frame: Extract<ClientMsg, { type: "sub" }> = { type: "sub" };
    if (symbols.length > 0) frame.symbols = symbols;
    if (channels.length > 0) frame.channels = channels;
    this.transport.send(frame);
    for (const s of symbols) this.synced.add(s);
    for (const ch of channels) this.syncedChannels.add(ch);
  }

  /** 将本地引用计数状态与已同步给服务端的状态做差量合帧：一次最多发送一帧 unsub + 一帧 sub。 */
  flushDiff(): void {
    if (!this.transport.isOpen()) return;
    const desired = this.hidden ? [] : [...this.refs.keys()];
    const desiredSet = new Set(desired);
    const removed = [...this.synced].filter((s) => !desiredSet.has(s));
    const added = desired.filter((s) => !this.synced.has(s));

    const desiredChannels = this.hidden ? [] : [...this.channelRefs.keys()];
    const desiredChannelSet = new Set(desiredChannels);
    const removedChannels = [...this.syncedChannels].filter((ch) => !desiredChannelSet.has(ch));
    const addedChannels = desiredChannels.filter((ch) => !this.syncedChannels.has(ch));

    if (removed.length > 0 || removedChannels.length > 0) {
      const frame: Extract<ClientMsg, { type: "unsub" }> = { type: "unsub" };
      if (removed.length > 0) frame.symbols = removed;
      if (removedChannels.length > 0) frame.channels = removedChannels;
      this.transport.send(frame);
      for (const s of removed) this.synced.delete(s);
      for (const ch of removedChannels) this.syncedChannels.delete(ch);
    }
    if (added.length > 0 || addedChannels.length > 0) {
      const frame: Extract<ClientMsg, { type: "sub" }> = { type: "sub" };
      if (added.length > 0) frame.symbols = added;
      if (addedChannels.length > 0) frame.channels = addedChannels;
      this.transport.send(frame);
      for (const s of added) this.synced.add(s);
      for (const ch of addedChannels) this.syncedChannels.add(ch);
    }
  }

  clearSynced(): void {
    this.clearFlushTimer();
    this.synced.clear();
    this.syncedChannels.clear();
  }

  clearFlushTimer(): void {
    clearTimeout(this.flushTimer);
    this.flushTimer = undefined;
  }

  private scheduleFlush(): void {
    if (!this.transport.isActive() || !this.transport.isOpen()) return;
    if (this.flushTimer) return;
    this.flushTimer = setTimeout(() => {
      this.flushTimer = undefined;
      this.flushDiff();
    }, SUB_FLUSH_MS);
  }
}
