// WS 告警回执限速队列：Set 去重 + 有界容量 500 + 半速令牌节奏发送。
import { WS_LIMITS } from "@hq/shared";

/** ACK 发送速率：上行帧上限的一半（超限服务端直接断连，docs/architecture/03-data-and-contracts.md §7） */
const ACK_PER_SEC = Math.floor(WS_LIMITS.MAX_CLIENT_FRAMES_PER_SEC / 2);
const ACK_INTERVAL_MS = Math.ceil(1000 / ACK_PER_SEC);
/** 待确认 ACK 去重队列上限 */
const ACK_QUEUE_MAX = 500;

export interface AckTransport {
  isOpen(): boolean;
  sendAck(deliveryId: string): void;
}

/**
 * 限速 ACK 队列：发出一帧后定时器至少存活一个间隔，队列空时自动停止；
 * close() 仅停定时器并保留待发项，重连 onopen 后调用 pump() 继续发送；仅 clear() 清空队列。
 */
export class AckQueue {
  private readonly queue = new Set<string>();
  private timer?: ReturnType<typeof setInterval>;
  private readonly transport: AckTransport;

  constructor(transport: AckTransport) {
    this.transport = transport;
  }

  enqueue(deliveryId: string): void {
    if (this.queue.has(deliveryId)) return;
    if (this.queue.size >= ACK_QUEUE_MAX) {
      const oldest = this.queue.values().next().value;
      if (oldest !== undefined) this.queue.delete(oldest);
    }
    this.queue.add(deliveryId);
    this.pump();
  }

  pump(): void {
    if (this.timer || this.queue.size === 0 || !this.transport.isOpen()) return;
    const tick = () => {
      const first = this.transport.isOpen() ? this.queue.values().next() : undefined;
      if (first?.done !== false) {
        this.stop();
        return;
      }
      const id = first.value;
      this.queue.delete(id);
      this.transport.sendAck(id);
    };
    tick();
    this.timer = setInterval(tick, ACK_INTERVAL_MS);
  }

  stop(): void {
    clearInterval(this.timer);
    this.timer = undefined;
  }

  clear(): void {
    this.stop();
    this.queue.clear();
  }
}
