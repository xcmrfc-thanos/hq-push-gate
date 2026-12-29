import { ApiError } from "@hq/api-client";

/** 错误码 → 用户文案（docs/architecture/05-security-and-api.md §3 注册表）。40010 等校验类错误由服务端给出中文原因，直接透传。 */
const CODE_MESSAGES: Record<number, string> = {
  40101: "登录已过期，请重新登录",
  40103: "服务内部鉴权失败，请稍后重试",
  40300: "没有权限执行该操作",
  40301: "该功能当前未开启",
  40310: "当前套餐不含该渠道权限",
  40401: "资源不存在或已被删除",
  40902: "资源已存在，请勿重复创建",
  42201: "条件不在白名单内或格式非法",
  42901: "请求过于频繁，请稍后再试",
  42910: "已超出套餐订阅配额，可升级套餐或退订后重试",
  50000: "服务异常，请稍后重试",
  50300: "依赖服务暂不可用，请稍后重试",
  50310: "选股服务暂不可用，请稍后重试",
  50311: "通知渠道配置缺失，请联系管理员",
  50312: "通知渠道连通性测试失败，请检查配置后重试",
};

/**
 * 统一错误文案：展示本地化中文文案，不直接暴露原始 error.message。
 * overrides 用于同一错误码在特定场景下的语义差异（如登录页 40101 = 账号或密码错误）。
 */
export function errorMessage(
  e: unknown,
  overrides: Record<number, string> = {},
  fallback = "操作失败，请稍后重试",
): string {
  if (e instanceof ApiError) {
    const byCode = overrides[e.code] ?? CODE_MESSAGES[e.code];
    if (byCode) return byCode;
    if (e.status === 429) return "请求过于频繁，请稍后再试";
    if (e.status === 401) return overrides[40101] ?? CODE_MESSAGES[40101] ?? "登录已过期，请重新登录";
    if (e.status === 403) return "没有权限执行该操作";
    if (e.status === 404) return "接口不存在，请确认服务已部署";
    if (e.status >= 500) return "服务暂不可用，请稍后重试";
    return e.message || fallback;
  }
  if (e instanceof Error && e.name === "TimeoutError") return "请求超时，请稍后重试";
  if (e instanceof TypeError) return "网络异常，请检查网络后重试";
  return fallback;
}
