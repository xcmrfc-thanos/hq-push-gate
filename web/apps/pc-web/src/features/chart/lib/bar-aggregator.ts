import type { KlineBar, QuotePush } from "@hq/shared";
import type { KLineData } from "klinecharts";

const MINUTE_MS = 60_000;

export function klineBarToData(b: KlineBar): KLineData {
  return { timestamp: b.t, open: b.o, high: b.h, low: b.l, close: b.c, volume: b.v };
}

/**
 * 1 分钟 K 线增量聚合：REST 历史为每根 bar 成交量；实时 tick 的 vol 是累计量，按相邻差值累加。
 * 每个标的一个实例（切换标的必须 reset），避免把上一个标的的累计量带入差值。
 */
export class MinuteBarAggregator {
  private bars: KLineData[] = [];
  private lastCumVol: number | null = null;
  private readonly capacity: number;
  private readonly bucketMs: number;

  constructor(capacity = 500, bucketMs = MINUTE_MS) {
    this.capacity = capacity;
    this.bucketMs = bucketMs;
  }

  reset(): void {
    this.bars = [];
    this.lastCumVol = null;
  }

  /** 用历史 bar 播种；保留历史之后已由实时 tick 聚合出的 bar（历史晚到时不丢实时数据）。 */
  seed(history: KLineData[]): void {
    const lastHist = history[history.length - 1]?.timestamp ?? Number.NEGATIVE_INFINITY;
    const live = this.bars.filter((b) => b.timestamp > lastHist);
    this.bars = [...history, ...live].slice(-this.capacity);
  }

  /** 应用一笔 tick，返回被更新/新建的 bar；早于最后一根 bar 的乱序 tick 返回 null。 */
  apply(q: Pick<QuotePush, "last" | "vol" | "ts">): KLineData | null {
    const bucket = Math.floor(q.ts / this.bucketMs) * this.bucketMs;
    const last = this.bars[this.bars.length - 1];
    if (last && bucket < last.timestamp) return null;

    const delta = this.lastCumVol == null ? 0 : Math.max(0, q.vol - this.lastCumVol);
    this.lastCumVol = q.vol;

    if (!last || last.timestamp !== bucket) {
      const bar: KLineData = {
        timestamp: bucket,
        open: q.last,
        high: q.last,
        low: q.last,
        close: q.last,
        volume: delta,
      };
      this.bars.push(bar);
      if (this.bars.length > this.capacity) this.bars.shift();
      return bar;
    }
    last.high = Math.max(last.high, q.last);
    last.low = Math.min(last.low, q.last);
    last.close = q.last;
    last.volume = (last.volume ?? 0) + delta;
    return { ...last };
  }

  snapshot(): KLineData[] {
    return this.bars.map((b) => ({ ...b }));
  }
}
