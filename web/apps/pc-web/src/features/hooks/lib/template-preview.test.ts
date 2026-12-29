import { HOOK_TEMPLATE_VARIABLES } from "@hq/shared";
import { describe, expect, it } from "vitest";
import { buildCanonicalTemplateSample, buildHookTemplatePreview, HOOK_TEMPLATE_VARS_HELP } from "./template-preview";

describe("Hook 模板实时预览（12 个统一规范变量）", () => {
  it("内置模拟样本严格包含且仅包含 12 个统一规范变量", () => {
    const sample = buildCanonicalTemplateSample();
    expect(Object.keys(sample)).toEqual([...HOOK_TEMPLATE_VARIABLES]);
    expect("hit_reason" in sample).toBe(false);
    for (const v of HOOK_TEMPLATE_VARIABLES) {
      expect(HOOK_TEMPLATE_VARS_HELP).toContain(`{{${v}}}`);
    }
    expect(HOOK_TEMPLATE_VARS_HELP).not.toContain("first_symbol");
  });

  it("Webhook 模板渲染为合法 JSON 并自动美化", () => {
    const preview = buildHookTemplatePreview(
      "webhook",
      '{"event":"{{event_type}}","symbol":"{{symbol}}","name":"{{name}}","pct":{{pct}}}',
    );
    expect(preview.kind).toBe("json");
    expect(preview.jsonValid).toBe(true);
    expect(preview.isDefault).toBe(false);
    expect(preview.title).toBe("最终 Webhook JSON");
    expect(JSON.parse(preview.content)).toMatchObject({
      event: "alert",
      symbol: "600519",
      name: "贵州茅台",
      pct: 3.25,
    });
  });

  it("Webhook 非 JSON 模板保留原文并标记 jsonValid=false；空模板输出 12 字段默认 JSON", () => {
    const textPreview = buildHookTemplatePreview("webhook", "告警：{{name}} 涨幅 {{pct}}%");
    expect(textPreview.jsonValid).toBe(false);
    expect(textPreview.content).toBe("告警：贵州茅台 涨幅 3.25%");

    const defaultPreview = buildHookTemplatePreview("webhook", "");
    expect(defaultPreview.isDefault).toBe(true);
    expect(defaultPreview.jsonValid).toBe(true);
    const parsed = JSON.parse(defaultPreview.content) as Record<string, unknown>;
    expect(Object.keys(parsed)).toEqual([...HOOK_TEMPLATE_VARIABLES]);
  });

  it("飞书/钉钉/企业微信默认与自定义模板全部使用规范变量（不含 hit_reason）", () => {
    const feishuDefault = buildHookTemplatePreview("feishu", "");
    expect(feishuDefault.kind).toBe("feishu-card");
    const card = JSON.parse(feishuDefault.content) as {
      msg_type: string;
      card: { elements: Array<{ content: string }> };
    };
    expect(card.msg_type).toBe("interactive");
    expect(card.card.elements[0]?.content).toContain("贵州茅台");
    expect(card.card.elements[0]?.content).toContain("600519");

    const ddDefault = buildHookTemplatePreview("dd", "");
    expect(ddDefault.kind).toBe("markdown");
    expect(ddDefault.title).toBe("钉钉 Markdown 预览（默认模板）");
    expect(ddDefault.content).toContain("详情：");

    const wecom = buildHookTemplatePreview("wecom", "**{{radar_name}}** {{symbol}} {{title}} ({{count}})");
    expect(wecom.kind).toBe("markdown");
    expect(wecom.title).toBe("企业微信 Markdown 预览");
    expect(wecom.content).toContain("600519");
    expect(wecom.content).toContain("强势放量雷达");
  });
});
