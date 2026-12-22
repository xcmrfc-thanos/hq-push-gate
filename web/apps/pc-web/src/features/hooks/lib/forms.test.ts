import { ApiError } from "@hq/api-client";
import { describe, expect, it } from "vitest";
import {
  BATCH_WINDOW_OPTIONS,
  buildChannelDefaultOptions,
  buildEndpointFormValues,
  buildEndpointInputFromForm,
  buildEndpointUpdatePayload,
  buildHookTemplatePreview,
  buildQuietHoursJson,
  buildRadarUpdateInput,
  buildWebhookBindingPayload,
  isDeveloperConfigNotActivated,
  isMaskedWebhookValue,
  isWebhookBindingFieldDirty,
  normalizeBatchWindowSec,
  parseEndpointIdsJson,
  parseQuietHoursJson,
  parseRadarSymbols,
  summarizeEndpointHealth,
  validateHttpsHookUrl,
  validateQuietHoursClock,
} from "./forms";

describe("buildWebhookBindingPayload", () => {
  it("未修改字段为 undefined，不发送覆盖后端；显式清空传空串", () => {
    const payload = buildWebhookBindingPayload(
      { feishu: "https://open.feishu.cn/hook/a", dingtalk: "", channelDefault: "email" },
      new Set(["dingtalk", "channelDefault"]),
    );
    expect(payload.feishu).toBeUndefined();
    expect(payload.dingtalk).toBe("");
    expect(payload.channelDefault).toBe("email");
    expect(Object.keys(JSON.parse(JSON.stringify(payload)))).toEqual(["dingtalk", "channelDefault"]);
  });

  it("Select 清空（undefined）且字段被改动时按显式清空传空串", () => {
    const payload = buildWebhookBindingPayload({ channelDefault: undefined }, new Set(["channelDefault"]));
    expect(payload.channelDefault).toBe("");
    expect(payload.feishu).toBeUndefined();
    expect(payload.dingtalk).toBeUndefined();
  });

  it("掩码回显即使被标记 dirty 也不回传后端，真实修改才提交", () => {
    const original = {
      feishu: "https://open.feishu.cn/open-apis/bot/v2/hook/abc|***",
      dingtalk: "https://oapi.dingtalk.com/robot/send?access_token=***|***",
      channelDefault: "email",
    };
    // 用户触碰后原样退回掩码值：dirty 集合可能残留，但不得回传掩码串
    const masked = buildWebhookBindingPayload(original, new Set(["feishu", "dingtalk"]), original);
    expect(masked.feishu).toBeUndefined();
    expect(masked.dingtalk).toBeUndefined();
    expect(masked.channelDefault).toBeUndefined();

    // 用户输入真实新 Webhook：正常提交
    const edited = buildWebhookBindingPayload(
      { ...original, feishu: "https://open.feishu.cn/open-apis/bot/v2/hook/new-secret" },
      new Set(["feishu"]),
      original,
    );
    expect(edited.feishu).toBe("https://open.feishu.cn/open-apis/bot/v2/hook/new-secret");
    expect(edited.dingtalk).toBeUndefined();
  });

  it("掩码字段被清空或改成仍含 *** 的值：清空显式解绑，含掩码的修改不回传", () => {
    const original = {
      feishu: "https://open.feishu.cn/open-apis/bot/v2/hook/abc|***",
      dingtalk: "https://oapi.dingtalk.com/robot/send?access_token=***|***",
    };
    const cleared = buildWebhookBindingPayload(
      { ...original, feishu: "", dingtalk: "" },
      new Set(["feishu", "dingtalk"]),
      original,
    );
    expect(cleared.feishu).toBe("");
    expect(cleared.dingtalk).toBe("");

    const stillMasked = buildWebhookBindingPayload(
      { ...original, dingtalk: "https://oapi.dingtalk.com/robot/send?access_token=***" },
      new Set(["dingtalk"]),
      original,
    );
    expect(stillMasked.dingtalk).toBeUndefined();
  });

  it("字段改回原值、空值未改动不视为 dirty；清空 Select 视为改动", () => {
    expect(isWebhookBindingFieldDirty("feishu", "https://a.test/hook|***", { feishu: "https://a.test/hook|***" })).toBe(
      false,
    );
    expect(isMaskedWebhookValue("https://a.test/hook|***")).toBe(true);
    expect(isMaskedWebhookValue("https://a.test/hook|secret")).toBe(false);
    expect(isWebhookBindingFieldDirty("feishu", "https://a.test/hook", { feishu: "https://a.test/hook" })).toBe(false);
    expect(isWebhookBindingFieldDirty("feishu", "https://b.test/hook", { feishu: "https://a.test/hook" })).toBe(true);
    expect(isWebhookBindingFieldDirty("channelDefault", undefined, { channelDefault: "email" })).toBe(true);
    expect(isWebhookBindingFieldDirty("channelDefault", "", { channelDefault: undefined })).toBe(false);
  });
});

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

describe("开放平台未开通与套餐渠道", () => {
  it("仅 ApiError code===40401 判定未开通，5xx/网络错误不算", () => {
    expect(isDeveloperConfigNotActivated(new ApiError(404, 40401, "not found"))).toBe(true);
    expect(isDeveloperConfigNotActivated(new ApiError(500, 50000, "boom"))).toBe(false);
    expect(isDeveloperConfigNotActivated(new ApiError(502, -1, "Bad Gateway"))).toBe(false);
    expect(isDeveloperConfigNotActivated(new TypeError("network down"))).toBe(false);
    expect(isDeveloperConfigNotActivated(null)).toBe(false);
  });

  it("allowSms===true 才补充 sms 选项", () => {
    expect(buildChannelDefaultOptions(false).map((o) => o.value)).toEqual(["feishu", "dd", "email"]);
    expect(buildChannelDefaultOptions(undefined).map((o) => o.value)).not.toContain("sms");
    expect(buildChannelDefaultOptions(true).map((o) => o.value)).toEqual(["feishu", "dd", "email", "sms"]);
  });
});

describe("多端点与雷达日志辅助", () => {
  it("编辑端点勾选清除密钥时透传 clearSecret:true，否则省略", () => {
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

  it("解析 endpointIdsJson 与 symbolsJson", () => {
    expect(parseEndpointIdsJson('["ep1","ep2"]')).toEqual(["ep1", "ep2"]);
    expect(parseEndpointIdsJson("bad json")).toEqual([]);
    expect(parseEndpointIdsJson(null)).toEqual([]);
    expect(
      parseRadarSymbols(
        JSON.stringify([
          { symbol: "600519", name: "贵州茅台", pct: 1.2, last: 1600 },
          "000001",
          { code: "00700" },
          { bad: true },
        ]),
      ),
    ).toEqual([
      { symbol: "600519", name: "贵州茅台", pct: 1.2, last: 1600 },
      { symbol: "000001" },
      { symbol: "00700" },
    ]);
    expect(parseRadarSymbols("{bad")).toEqual([]);
  });

  it("编辑雷达保留原条件并回传新端点/频率", () => {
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
  it("解析冻结契约 JSON；null/空串/畸形 JSON 保守视为关闭并回退默认值", () => {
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
    expect(
      buildQuietHoursJson({
        quietHoursEnabled: true,
        quietHoursStart: "00:30",
        quietHoursEnd: "06:00",
        quietHoursTz: "",
      }),
    ).toBe('{"start":"00:30","end":"06:00","tz":"Asia/Shanghai"}');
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

describe("端点治理表单（聚合窗口 + 静默时段）", () => {
  it("聚合窗口选项覆盖 0/10/30/60 并归一非法值", () => {
    expect(BATCH_WINDOW_OPTIONS.map((o) => o.value)).toEqual([0, 10, 30, 60]);
    expect(normalizeBatchWindowSec(undefined)).toBe(0);
    expect(normalizeBatchWindowSec(null)).toBe(0);
    expect(normalizeBatchWindowSec(-10)).toBe(0);
    expect(normalizeBatchWindowSec(Number.NaN)).toBe(0);
    expect(normalizeBatchWindowSec(10)).toBe(10);
    expect(normalizeBatchWindowSec(15.9)).toBe(15);
    expect(normalizeBatchWindowSec(9999)).toBe(3600);
  });

  it("编辑端点回填 V6 字段，表单转输入严格提交 quietHoursJson/batchWindowSec", () => {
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
      name: "飞书群",
      endpointType: "feishu",
      quietHoursEnabled: true,
      quietHoursStart: "22:00",
      quietHoursEnd: "08:00",
      quietHoursTz: "Asia/Shanghai",
      batchWindowSec: 30,
      secret: "",
      clearSecret: false,
    });

    const input = buildEndpointInputFromForm(formValues);
    expect(input.quietHoursJson).toBe('{"start":"22:00","end":"08:00","tz":"Asia/Shanghai"}');
    expect(input.batchWindowSec).toBe(30);
    expect(input.endpointType).toBe("feishu");
    expect("quietHoursEnabled" in input).toBe(false);
    expect("quietHoursStart" in input).toBe(false);
    expect(input).toMatchObject({ name: "飞书群", enabled: true, tradingHoursOnly: true });
  });

  it("关闭静默时段时提交 null（显式解除静默），聚合窗口默认 0", () => {
    const ep = {
      id: "ep-2",
      name: "Webhook",
      endpointType: "webhook" as const,
      url: "https://a.test/hook",
      secretMasked: "",
      templateBody: "",
      tradingHoursOnly: false,
      enabled: true,
      quietHoursJson: "",
    };
    const formValues = buildEndpointFormValues(ep);
    expect(formValues.quietHoursEnabled).toBe(false);
    expect(formValues.quietHoursStart).toBe("22:00");
    expect(formValues.batchWindowSec).toBe(0);
    const input = buildEndpointInputFromForm(formValues);
    expect(input).toHaveProperty("quietHoursJson", null);
    expect(input.batchWindowSec).toBe(0);
  });
});

describe("端点健康度视图模型", () => {
  it("healthy 绿 / degraded 红并展示连续失败次数", () => {
    expect(summarizeEndpointHealth({})).toEqual({
      status: "healthy",
      color: "green",
      label: "健康",
      failures: 0,
      failuresLabel: "无连续失败",
      lastErrorAt: null,
    });
    expect(
      summarizeEndpointHealth({
        healthStatus: "healthy",
        consecutiveFailures: 0,
        lastErrorAt: null,
      }),
    ).toMatchObject({ status: "healthy", color: "green", label: "健康", failuresLabel: "无连续失败" });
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
    expect(summarizeEndpointHealth({ healthStatus: "degraded", consecutiveFailures: -2 })).toMatchObject({
      failures: 0,
      failuresLabel: "无连续失败",
    });
  });
});

describe("Hook 模板实时预览", () => {
  it("Webhook 模板渲染为合法 JSON 并自动美化", () => {
    const preview = buildHookTemplatePreview("webhook", '{"symbol":"{{symbol}}","name":"{{name}}","pct":{{pct}}}');
    expect(preview.kind).toBe("json");
    expect(preview.jsonValid).toBe(true);
    expect(preview.isDefault).toBe(false);
    expect(preview.title).toBe("最终 Webhook JSON");
    expect(preview.content).toContain('"symbol": "600519"');
    expect(preview.content).toContain('"name": "贵州茅台"');
    expect(preview.content).toContain('"pct": 3.25');
    expect(preview.sample.symbol).toBe("600519");
  });

  it("Webhook 非 JSON 模板保留原文并标记 jsonValid=false；空模板展示默认样本 JSON", () => {
    const textPreview = buildHookTemplatePreview("webhook", "告警：{{name}} 涨幅 {{pct}}%");
    expect(textPreview.jsonValid).toBe(false);
    expect(textPreview.content).toBe("告警：贵州茅台 涨幅 3.25%");
    expect(textPreview.rendered).toBe("告警：贵州茅台 涨幅 3.25%");

    const defaultPreview = buildHookTemplatePreview("webhook", "");
    expect(defaultPreview.isDefault).toBe(true);
    expect(defaultPreview.jsonValid).toBe(true);
    expect(defaultPreview.title).toContain("默认模板");
    expect(JSON.parse(defaultPreview.content)).toMatchObject({ symbol: "600519", name: "贵州茅台" });
  });

  it("飞书卡片输出交互卡片 JSON，钉钉/企微输出 Markdown 渲染文本", () => {
    const feishu = buildHookTemplatePreview("feishu", "【{{name}}（{{symbol}}）】现价 {{price}}");
    expect(feishu.kind).toBe("feishu-card");
    expect(feishu.title).toContain("飞书卡片预览");
    const card = JSON.parse(feishu.content) as {
      msg_type: string;
      card: { elements: Array<{ content: string }> };
    };
    expect(card.msg_type).toBe("interactive");
    expect(card.card.elements[0]?.content).toBe("【贵州茅台（600519）】现价 1688");

    const dd = buildHookTemplatePreview("dd", "### {{name}}\n涨幅 {{pct}}%");
    expect(dd.kind).toBe("markdown");
    expect(dd.title).toBe("钉钉 Markdown 预览");
    expect(dd.content).toBe("### 贵州茅台\n涨幅 3.25%");

    const wecom = buildHookTemplatePreview("wecom", "**{{symbol}}** {{hit_reason}}");
    expect(wecom.kind).toBe("markdown");
    expect(wecom.title).toBe("企业微信 Markdown 预览");
    expect(wecom.content).toBe("**600519** 涨幅 ≥ 3%");
  });
});
