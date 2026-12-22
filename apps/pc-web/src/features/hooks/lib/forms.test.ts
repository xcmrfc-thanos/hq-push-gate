import { describe, expect, it } from "vitest";
import {
  buildWebhookBindingPayload,
  isMaskedWebhookValue,
  isWebhookBindingFieldDirty,
  validateHttpsHookUrl,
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
