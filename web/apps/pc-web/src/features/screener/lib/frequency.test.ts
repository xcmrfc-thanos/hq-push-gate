import { describe, expect, it } from "vitest";
import { assessFrequency, FREQUENCY_WARN_THRESHOLD, isOverFrequency } from "./frequency";

const preview = (avg: number) => ({
  days: 30,
  avg_daily: avg,
  max_daily: avg * 2,
  min_daily: avg / 2,
  recent: [{ date: "2026-12-01", hits: avg }],
});

describe("screener frequency preview", () => {
  it("日均超过 30 只判定过频并提示收紧阈值", () => {
    expect(isOverFrequency(preview(FREQUENCY_WARN_THRESHOLD))).toBe(false);
    expect(isOverFrequency(preview(FREQUENCY_WARN_THRESHOLD + 0.1))).toBe(true);
    const result = assessFrequency(preview(45.2));
    expect(result.level).toBe("warning");
    expect(result.title).toContain("45.2");
    expect(result.detail).toContain("收紧阈值");
  });

  it("频次适中时展示近 30 天日均与区间", () => {
    const result = assessFrequency({ ...preview(12.5), note: "盘面平稳" });
    expect(result.level).toBe("info");
    expect(result.title).toContain("近 30 天日均命中 12.5 只");
    expect(result.title).toContain("峰值 25 只");
    expect(result.detail).toBe("盘面平稳");
  });
});
