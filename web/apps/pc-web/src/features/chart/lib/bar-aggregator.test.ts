import { describe, expect, it } from "vitest";
import { MinuteBarAggregator } from "./bar-aggregator";

const t0 = 1_700_000_040_000; // 整分钟

describe("MinuteBarAggregator", () => {
  it("同一分钟内更新高低收，成交量按累计量差值累加", () => {
    const agg = new MinuteBarAggregator();
    agg.apply({ last: 10, vol: 1000, ts: t0 + 1000 });
    agg.apply({ last: 12, vol: 1500, ts: t0 + 2000 });
    const bar = agg.apply({ last: 9, vol: 1600, ts: t0 + 3000 });
    expect(bar).toMatchObject({ timestamp: t0, open: 10, high: 12, low: 9, close: 9, volume: 600 });
  });

  it("跨分钟新建 bar，乱序旧 tick 被忽略", () => {
    const agg = new MinuteBarAggregator();
    agg.apply({ last: 10, vol: 100, ts: t0 });
    const next = agg.apply({ last: 11, vol: 150, ts: t0 + 60_000 });
    expect(next).toMatchObject({ timestamp: t0 + 60_000, open: 11, volume: 50 });
    expect(agg.apply({ last: 1, vol: 160, ts: t0 + 1000 })).toBeNull();
  });

  it("reset 后不沿用上一个标的的累计量（切换标的首根量能不虚高）", () => {
    const agg = new MinuteBarAggregator();
    agg.apply({ last: 10, vol: 9_000_000, ts: t0 });
    agg.reset();
    agg.seed([{ timestamp: t0, open: 5, high: 5, low: 5, close: 5, volume: 20 }]);
    const bar = agg.apply({ last: 6, vol: 300, ts: t0 + 5000 });
    expect(bar).toMatchObject({ timestamp: t0, high: 6, close: 6, volume: 20 });
  });

  it("历史晚到时保留其后的实时 bar", () => {
    const agg = new MinuteBarAggregator();
    agg.apply({ last: 10, vol: 100, ts: t0 + 120_000 });
    agg.seed([{ timestamp: t0, open: 5, high: 5, low: 5, close: 5, volume: 1 }]);
    expect(agg.snapshot().map((b) => b.timestamp)).toEqual([t0, t0 + 120_000]);
  });

  it("支持自定义周期桶宽（如 5m 聚合）", () => {
    const MINUTE = 60_000;
    const bucketMs = 5 * MINUTE;
    const bucket = Math.floor(t0 / bucketMs) * bucketMs;
    const agg = new MinuteBarAggregator(500, bucketMs);
    agg.apply({ last: 10, vol: 100, ts: bucket });
    const same = agg.apply({ last: 11, vol: 150, ts: bucket + 4 * MINUTE });
    expect(same).toMatchObject({ timestamp: bucket, high: 11, volume: 50 });
    const next = agg.apply({ last: 12, vol: 180, ts: bucket + bucketMs });
    expect(next).toMatchObject({ timestamp: bucket + bucketMs, open: 12, volume: 30 });
  });

  it("applyKline 权威覆盖同时间戳闭合 bar、追加新闭合 bar 并按时间序修正早先 bar", () => {
    const agg = new MinuteBarAggregator();
    agg.seed([{ timestamp: t0, open: 10, high: 10.5, low: 9.8, close: 10.2, volume: 100 }]);

    // 覆盖最新一根 bar
    const overwrite = agg.applyKline({
      symbol: "A_SHARE:600000",
      period: 1,
      begin_ts: t0,
      open: 10,
      high: 10.8,
      low: 9.7,
      close: 10.6,
      volume: 150,
      amount: 1560,
    });
    expect(overwrite.isLatest).toBe(true);
    expect(overwrite.bar).toMatchObject({ timestamp: t0, high: 10.8, close: 10.6, volume: 150, turnover: 1560 });

    // 追加下一分钟闭合 bar
    const appended = agg.applyKline({
      symbol: "A_SHARE:600000",
      period: 1,
      begin_ts: t0 + 60_000,
      open: 10.6,
      high: 11,
      low: 10.5,
      close: 10.9,
      volume: 200,
      amount: 2150,
    });
    expect(appended.isLatest).toBe(true);
    expect(agg.snapshot().map((b) => b.timestamp)).toEqual([t0, t0 + 60_000]);

    // 修正早先 bar（非最新）
    const earlier = agg.applyKline({
      symbol: "A_SHARE:600000",
      period: 1,
      begin_ts: t0,
      open: 10,
      high: 10.9,
      low: 9.7,
      close: 10.7,
      volume: 160,
      amount: 1660,
    });
    expect(earlier.isLatest).toBe(false);
    expect(agg.snapshot()[0]?.close).toBe(10.7);
  });
});
