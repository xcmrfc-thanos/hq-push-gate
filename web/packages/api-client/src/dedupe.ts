/** 有界去重集合：按 deliveryId 幂等（WS 推送与 REST 补拉共用同一实例，docs/architecture/03-data-and-contracts.md §7-2）。 */
export class DeliveryDeduper {
  private readonly seen = new Set<string>();
  private readonly capacity: number;

  constructor(capacity = 5000) {
    this.capacity = capacity;
  }

  /** 首次出现返回 true 并记录；重复返回 false。超容量按插入顺序淘汰最早项。 */
  claim(id: string): boolean {
    if (this.seen.has(id)) return false;
    this.seen.add(id);
    if (this.seen.size > this.capacity) {
      const oldest = this.seen.values().next().value;
      if (oldest !== undefined) this.seen.delete(oldest);
    }
    return true;
  }

  reset(): void {
    this.seen.clear();
  }
}
