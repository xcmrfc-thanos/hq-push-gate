import type { KlinePush } from "@hq/api-client";
import type { KlineBar, QuotePush } from "@hq/shared";
import type { KLineData } from "klinecharts";

const MINUTE_MS = 60_000;

export function klineBarToData(b: KlineBar): KLineData {
  return { timestamp: b.t, open: b.o, high: b.h, low: b.l, close: b.c, volume: b.v };
}

/** 服务端闭合 K 线推送帧转图表数据结构。 */
export function klinePushToData(k: KlinePush): KLineData {
  return {
    timestamp: k.begin_ts,
    open: k.open,
    high: k.high,
    low: k.low,
    close: k.close,
    volume: k.volume,
    turnover: k.amount,
  };
}

export interface AppliedKlineResult {
  bar: KLineData;
  /** 是否更新/追加了最新一根 bar（true 时可走增量 callback，false 时需 resetData 重绘）。 */
  isLatest: boolean;
}

/**
 * 周期 K 线增量聚合器：
 * - REST 历史与服务端闭合帧（onKline）提供权威单根 OHLCV；
 * - 实时 tick 的 vol 为当日累计量，按相邻差值累加到当前桶。
 * 每个标的一个实例（切换标的必须 reset），避免累计量跨标的污染。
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

  /** 应用一笔实时 tick，返回被更新或新建的 bar；早于最后一根 bar 的乱序 tick 返回 null。 */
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

  /** 应用服务端推送的闭合 K 线帧：覆盖同时间戳 bar 或按时间序插入/追加。 */
  applyKline(kline: KlinePush): AppliedKlineResult {
    const bar = klinePushToData(kline);
    const existingIdx = this.bars.findIndex((b) => b.timestamp === bar.timestamp);
    if (existingIdx >= 0) {
      this.bars[existingIdx] = bar;
      return { bar: { ...bar }, isLatest: existingIdx === this.bars.length - 1 };
    }
    const last = this.bars[this.bars.length - 1];
    if (!last || bar.timestamp > last.timestamp) {
      this.bars.push(bar);
      if (this.bars.length > this.capacity) this.bars.shift();
      return { bar: { ...bar }, isLatest: true };
    }
    const insertIdx = this.bars.findIndex((b) => b.timestamp > bar.timestamp);
    if (insertIdx >= 0) {
      this.bars.splice(insertIdx, 0, bar);
    } else {
      this.bars.push(bar);
    }
    if (this.bars.length > this.capacity) {
      this.bars.splice(0, this.bars.length - this.capacity);
    }
    return { bar: { ...bar }, isLatest: false };
  }

  snapshot(): KLineData[] {
    return this.bars.map((b) => ({ ...b }));
  }
}
