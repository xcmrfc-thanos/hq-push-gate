/**
 * i18n 初始化（@hq/web-core 统一管理）：pc-web / h5 / admin 共享同一份实例。
 * 各 app 在 main.tsx 里 import "@hq/web-core/i18n" 触发初始化副作用。
 *
 * 语言检测顺序：localStorage hq_lang → navigator.language → 默认 zh-CN。
 */
import i18next from "i18next";
import { initReactI18next } from "react-i18next";

export const zhCN = {
  common: {
    loading: "加载中…",
    error: "出错了",
    confirm: "确认",
    cancel: "取消",
    save: "保存",
    submit: "提交",
    reset: "重置",
    search: "搜索",
    refresh: "刷新",
    delete: "删除",
    edit: "编辑",
    close: "关闭",
    back: "返回",
    success: "操作成功",
    noData: "暂无数据",
    unknown: "未知",
  },
  nav: {
    mail: "邮件渠道",
    sms: "短信渠道",
    llm: "LLM 渠道",
    fewshot: "few-shot 样本",
    quality: "质量报表",
    users: "用户套餐",
    alerts: "我的告警",
    rules: "预警规则",
    market: "行情",
    settings: "设置",
  },
  auth: {
    login: "登录",
    logout: "退出登录",
    tokenRequired: "请先在右上角输入 X-Internal-Token",
  },
};

export const en = {
  common: {
    loading: "Loading…",
    error: "Something went wrong",
    confirm: "Confirm",
    cancel: "Cancel",
    save: "Save",
    submit: "Submit",
    reset: "Reset",
    search: "Search",
    refresh: "Refresh",
    delete: "Delete",
    edit: "Edit",
    close: "Close",
    back: "Back",
    success: "Success",
    noData: "No data",
    unknown: "Unknown",
  },
  nav: {
    mail: "Email Channel",
    sms: "SMS Channel",
    llm: "LLM Channel",
    fewshot: "Few-shot Samples",
    quality: "Quality Report",
    users: "User Plans",
    alerts: "My Alerts",
    rules: "Alert Rules",
    market: "Market",
    settings: "Settings",
  },
  auth: {
    login: "Sign in",
    logout: "Sign out",
    tokenRequired: "Please enter X-Internal-Token in the top right corner",
  },
};

export type I18nResources = typeof zhCN;

void i18next.use(initReactI18next).init({
  resources: {
    "zh-CN": { translation: zhCN },
    en: { translation: en },
  },
  lng: (() => {
    try {
      return localStorage.getItem("hq_lang") ?? navigator.language ?? "zh-CN";
    } catch {
      return "zh-CN";
    }
  })(),
  fallbackLng: "zh-CN",
  interpolation: { escapeValue: false },
});

export default i18next;
