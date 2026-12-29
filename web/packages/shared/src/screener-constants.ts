// AI 选股与策略雷达共享选项常量（PC/H5 共用）。
import type { AISortOption } from "./contracts/ai";
import { SCORE_SORT_OPTIONS } from "./score";

export { SCORE_SORT_OPTIONS };

/** 对话式选股快捷示例词 */
export const QUICK_PROMPTS: readonly string[] = [
  "涨幅超过3%且成交额大于1亿",
  "排除ST，只要主板",
  "叠加均线多头排列",
  "叠加MACD金叉并按成交额排序",
  "连涨3天且创20日新高",
];

/** 策略雷达与告警推送通道选项（含企业微信 wecom） */
export const CHANNEL_OPTIONS: readonly { value: string; label: string }[] = [
  { value: "webhook", label: "Webhook" },
  { value: "feishu", label: "飞书" },
  { value: "dd", label: "钉钉" },
  { value: "wecom", label: "企业微信" },
  { value: "email", label: "邮件" },
];

/** 策略雷达轮询周期选项（秒） */
export const INTERVAL_OPTIONS: readonly { value: number; label: string }[] = [
  { value: 30, label: "每 30 秒" },
  { value: 60, label: "每 1 分钟" },
  { value: 300, label: "每 5 分钟" },
  { value: 1800, label: "每 30 分钟" },
];

/** 选股排序兜底列表（/api/v1/ai/meta 未返回 sort_options 时使用） */
export const FALLBACK_SORTS: readonly AISortOption[] = [
  { value: "pct_desc", label: "涨幅由高到低" },
  { value: "pct_asc", label: "跌幅由深到浅" },
  { value: "amount_desc", label: "成交额由高到低" },
  { value: "volume_desc", label: "成交量由高到低" },
  { value: "last_desc", label: "股价由高到低" },
  { value: "last_asc", label: "股价由低到高" },
  ...SCORE_SORT_OPTIONS,
];
