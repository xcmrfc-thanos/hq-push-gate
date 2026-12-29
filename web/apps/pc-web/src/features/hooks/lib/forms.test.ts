import { ApiError } from "@hq/api-client";
import { describe, expect, it } from "vitest";
import {
  BATCH_WINDOW_OPTIONS,
  buildEndpointFormValues,
  buildEndpointInputFromForm,
  buildEndpointUpdatePayload,
  buildQuietHoursJson,
  buildRadarUpdateInput,
  isDeveloperConfigNotActivated,
  normalizeBatchWindowSec,
  parseEndpointIdsJson,
  parseQuietHoursJson,
  parseRadarSymbols,
  summarizeEndpointHealth,
  validateHttpsHookUrl,
  validateQuietHoursClock,
} from "./forms";

describe("validateHttpsHookUrl", () => {
  it("拒绝 http:// / 相对路径等非 https 地址", () => {
    expect(validateHttpsHookUrl("http://evil.test/hook")).toBe("回调地址必须以 https:// 开头");
    expect(validateHttpsHookUrl("/hooks/hq")).not.toBeNull();
    expect(validateHttpsHookUrl("https://ok.test/hook")).toBeNull();
  });

  it("空值：ws 模式允许，webhook 模式必填报错", () => {
    expect(validateHttpsHookUrl("", "ws")).toBeNull();
    expect(validateHttpsHookUrl(undefined, "webhook")).toBe("Webhook 模式必须填写 https:// 回调地址");
  });
});

describe("开放平台未开通判定", () => {
  it("仅 ApiError code===40401 判定未开通，5xx/网络错误不算", () => {
    expect(isDeveloperConfigNotActivated(new ApiError(404, 40401, "not found"))).toBe(true);
    expect(isDeveloperConfigNotActivated(new ApiError(500, 50000, "boom"))).toBe(false);
    expect(isDeveloperConfigNotActivated(new ApiError(502, -1, "Bad Gateway"))).toBe(false);
    expect(isDeveloperConfigNotActivated(new TypeError("network down"))).toBe(false);
    expect(isDeveloperConfigNotActivated(null)).toBe(false);
  });
});

describe("多端点与雷达日志辅助", () => {
  it("编辑端点勾选清除密钥时透传清除标记，否则省略", () => {
    const cleared = buildEndpointUpdatePayload({
      name: "ep",
      endpointType: "webhook",
      url: "https://a.test/hook",
      secret: "   ",
      clearSecret: true,
    });
    expect(cleared.clearSecret).toBe(true);
    expect(cleared.secret).toBeUndefined();

    const normal = buildEndpointUpdatePayload({
      name: "ep",
      endpointType: "feishu",
      url: "https://a.test/hook",
      secret: " new-secret ",
      clearSecret: false,
    });
    expect(normal.clearSecret).toBeUndefined();
    expect(normal.secret).toBe(" new-secret ");
  });

  it("严格解析 endpointIdsJson 与 RadarSymbolItem[]，丢弃非规范字符串或脏对象", () => {
    expect(parseEndpointIdsJson('["ep1","ep2"]')).toEqual(["ep1", "ep2"]);
    expect(parseEndpointIdsJson("bad json")).toEqual([]);
    expect(parseEndpointIdsJson(null)).toEqual([]);
    expect(
      parseRadarSymbols(
        JSON.stringify([
          { symbol: "600519", name: "贵州茅台", pct: 1.2, last: 1600 },
          "000001",
          { code: "00700" },
          { symbol: "000858", name: "五粮液" },
          { bad: true },
        ]),
      ),
    ).toEqual([
      { symbol: "600519", name: "贵州茅台", pct: 1.2, last: 1600 },
      { symbol: "000858", name: "五粮液" },
    ]);
    expect(parseRadarSymbols("{bad")).toEqual([]);
  });

  it("编辑雷达保留原条件并回传新端点与扫描频率", () => {
    const radar = {
      id: "r1",
      userId: "u1",
      name: "旧雷达",
      market: "A_SHARE",
      conditionJson: '{"indicator":"AMOUNT","op":">","value":100}',
      filtersJson: '{"exclude_st":true}',
      sortBy: "amount_desc",
      intervalSec: 60,
      channelPrefer: "webhook",
      endpointIdsJson: '["ep1"]',
      tradingHoursOnly: 1,
      cooldownSec: 300,
      status: 1,
      lastHitCount: 0,
    };
    const input = buildRadarUpdateInput(radar, {
      name: " 新雷达 ",
      market: "HK",
      intervalSec: 120,
      channelPrefer: "feishu",
      endpointIds: [" ep2 ", ""],
      tradingHoursOnly: false,
      cooldownSec: 600,
    });
    expect(input).toEqual({
      name: "新雷达",
      market: "HK",
      condition: { indicator: "AMOUNT", op: ">", value: 100 },
      filters: { exclude_st: true },
      sortBy: "amount_desc",
      intervalSec: 120,
      channelPrefer: "feishu",
      endpointIds: ["ep2"],
      tradingHoursOnly: false,
      cooldownSec: 600,
    });
  });
});

describe("静默时段（Quiet Hours DND）", () => {
  it("解析静默时段 JSON；null/空串/畸形 JSON 保守视为关闭并回退默认值", () => {
    const defaults = { enabled: false, start: "22:00", end: "08:00", tz: "Asia/Shanghai" };
    expect(parseQuietHoursJson(undefined)).toEqual(defaults);
    expect(parseQuietHoursJson(null)).toEqual(defaults);
    expect(parseQuietHoursJson("")).toEqual(defaults);
    expect(parseQuietHoursJson("null")).toEqual(defaults);
    expect(parseQuietHoursJson("{bad")).toEqual(defaults);
    expect(parseQuietHoursJson("[]")).toEqual(defaults);
    expect(parseQuietHoursJson('{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}')).toEqual({
      enabled: true,
      start: "22:00",
      end: "08:00",
      tz: "Asia/Shanghai",
    });
    expect(parseQuietHoursJson('{"start":"23:30","end":"07:15"}')).toEqual({
      enabled: true,
      start: "23:30",
      end: "07:15",
      tz: "Asia/Shanghai",
    });
    expect(parseQuietHoursJson('{"start":"","end":"08:00"}')).toEqual(defaults);
  });

  it("序列化为精确 {start,end,tz} 形态；关闭返回 null", () => {
    expect(
      buildQuietHoursJson({
        quietHoursEnabled: false,
        quietHoursStart: "22:00",
        quietHoursEnd: "08:00",
        quietHoursTz: "Asia/Shanghai",
      }),
    ).toBeNull();
    expect(
      buildQuietHoursJson({
        quietHoursEnabled: true,
        quietHoursStart: " 22:00 ",
        quietHoursEnd: "08:00 ",
        quietHoursTz: "Asia/Shanghai",
      }),
    ).toBe('{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}');
    expect(() =>
      buildQuietHoursJson({ quietHoursEnabled: true, quietHoursStart: "25:00", quietHoursEnd: "08:00" }),
    ).toThrow("静默时段开始");
    expect(() =>
      buildQuietHoursJson({ quietHoursEnabled: true, quietHoursStart: "22:00", quietHoursEnd: "8:00" }),
    ).toThrow("静默时段结束");
  });

  it("HH:mm 校验覆盖空值/越界/合法跨午夜时间", () => {
    expect(validateQuietHoursClock("")).toContain("请输入时间");
    expect(validateQuietHoursClock("9:00")).toContain("HH:mm");
    expect(validateQuietHoursClock("24:00")).toContain("HH:mm");
    expect(validateQuietHoursClock("22:60")).toContain("HH:mm");
    expect(validateQuietHoursClock("22:00")).toBeNull();
    expect(validateQuietHoursClock("00:00")).toBeNull();
    expect(validateQuietHoursClock("08:00")).toBeNull();
  });
});

describe("端点治理表单与健康度视图模型", () => {
  it("聚合窗口选项覆盖 0/10/30/60 并归一非法值", () => {
    expect(BATCH_WINDOW_OPTIONS.map((o) => o.value)).toEqual([0, 10, 30, 60]);
    expect(normalizeBatchWindowSec(undefined)).toBe(0);
    expect(normalizeBatchWindowSec(-10)).toBe(0);
    expect(normalizeBatchWindowSec(Number.NaN)).toBe(0);
    expect(normalizeBatchWindowSec(15.9)).toBe(15);
    expect(normalizeBatchWindowSec(9999)).toBe(3600);
  });

  it("编辑端点回填静默时段与聚合窗口，关闭静默提交 null", () => {
    const ep = {
      id: "ep-1",
      name: "飞书群",
      endpointType: "feishu" as const,
      url: "https://open.feishu.cn/hook/a",
      secretMasked: "********",
      templateBody: "{{name}}",
      tradingHoursOnly: true,
      enabled: true,
      quietHoursJson: '{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}',
      batchWindowSec: 30,
      healthStatus: "degraded" as const,
      consecutiveFailures: 10,
      lastErrorAt: "2026-01-01T00:00:00Z",
    };
    const formValues = buildEndpointFormValues(ep);
    expect(formValues).toMatchObject({
      quietHoursEnabled: true,
      quietHoursStart: "22:00",
      quietHoursEnd: "08:00",
      batchWindowSec: 30,
    });
    const input = buildEndpointInputFromForm(formValues);
    expect(input.quietHoursJson).toBe('{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}');
    expect("quietHoursEnabled" in input).toBe(false);

    const closedInput = buildEndpointInputFromForm({ ...formValues, quietHoursEnabled: false });
    expect(closedInput.quietHoursJson).toBeNull();
  });

  it("summarizeEndpointHealth 区分健康绿色与降级红色", () => {
    expect(summarizeEndpointHealth({})).toMatchObject({
      status: "healthy",
      color: "green",
      failuresLabel: "无连续失败",
    });
    expect(
      summarizeEndpointHealth({
        healthStatus: "degraded",
        consecutiveFailures: 10,
        lastErrorAt: "2026-02-01T10:00:00Z",
      }),
    ).toEqual({
      status: "degraded",
      color: "red",
      label: "降级",
      failures: 10,
      failuresLabel: "连续失败 10 次",
      lastErrorAt: "2026-02-01T10:00:00Z",
    });
  });
});
