import { describe, expect, it } from "vitest";
import { buildWebhookBindingPayload, validateHttpsHookUrl } from "./forms";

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
