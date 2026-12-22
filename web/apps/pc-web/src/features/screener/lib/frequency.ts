import type { AIFrequencyPreviewResp } from "@hq/shared";

/** 日均命中超过该阈值视为过频，提示用户收紧条件（冻结契约：近 30 天预览）。 */
export const FREQUENCY_WARN_THRESHOLD = 30;
export const FREQUENCY_PREVIEW_DAYS = 30;

export interface FrequencyAssessment {
  level: "info" | "warning";
  title: string;
  detail: string;
}

export function isOverFrequency(preview: Pick<AIFrequencyPreviewResp, "avg_daily">): boolean {
  return preview.avg_daily > FREQUENCY_WARN_THRESHOLD;
}

/** 频次预览文案：展示近 N 天日均/峰值命中，日均 > 30 只时明确提示收紧阈值。 */
export function assessFrequency(preview: AIFrequencyPreviewResp): FrequencyAssessment {
  const days = preview.days || FREQUENCY_PREVIEW_DAYS;
  const avg = Number(preview.avg_daily.toFixed(1));
  if (isOverFrequency(preview)) {
    return {
      level: "warning",
      title: `近 ${days} 天日均命中 ${avg} 只，命中过频`,
      detail: `日均超过 ${FREQUENCY_WARN_THRESHOLD} 只，建议收紧阈值、叠加过滤条件或拉长扫描间隔，避免推送过频。`,
    };
  }
  return {
    level: "info",
    title: `近 ${days} 天日均命中 ${avg} 只（峰值 ${preview.max_daily} 只 / 最低 ${preview.min_daily} 只）`,
    detail: preview.note ?? "频次适中，可作为策略雷达持续扫描。",
  };
}
