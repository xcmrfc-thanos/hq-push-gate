import { SCREENER_TEMPLATES } from "@hq/shared";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FAVORITES_STORAGE_KEY } from "../lib/favorites";
import { TemplateGallery } from "./template-gallery";

describe("TemplateGallery 模板库与收藏方案", () => {
  beforeEach(() => {
    localStorage.clear();
  });

  afterEach(() => cleanup());

  it("展示 8 套精选模板并一键套用条件/过滤/排序", () => {
    const onApply = vi.fn();
    render(<TemplateGallery current={null} onApply={onApply} />);
    for (const t of SCREENER_TEMPLATES) {
      expect(screen.queryByRole("button", { name: `套用模板 ${t.name}` })).not.toBeNull();
    }
    fireEvent.click(screen.getByRole("button", { name: "套用模板 低估值高 ROE 蓝筹" }));
    expect(onApply).toHaveBeenCalledWith(
      expect.objectContaining({
        condition: SCREENER_TEMPLATES.find((t) => t.id === "low_valuation_roe")?.condition,
        filters: { pe_max: 20, roe_min: 15, exclude_st: true },
        sortBy: "roe_desc",
      }),
    );
  });

  it("收藏当前方案写入 localStorage，可一键复跑与删除", () => {
    const onApply = vi.fn();
    const current = {
      condition: { type: "PCT_CHANGE", threshold: 5 },
      filters: { exclude_st: true },
      sortBy: "pct_desc",
    };
    render(<TemplateGallery current={current} onApply={onApply} />);
    fireEvent.change(screen.getByLabelText("收藏方案名称"), { target: { value: "强势突破" } });
    fireEvent.click(screen.getByRole("button", { name: "收藏当前方案" }));

    const stored = JSON.parse(localStorage.getItem(FAVORITES_STORAGE_KEY) || "[]") as Array<{
      name: string;
      filters?: Record<string, unknown>;
    }>;
    expect(stored).toHaveLength(1);
    expect(stored[0]?.name).toBe("强势突破");
    expect(stored[0]?.filters).toEqual({ exclude_st: true });

    fireEvent.click(screen.getByRole("button", { name: "复跑收藏 强势突破" }));
    expect(onApply).toHaveBeenCalledWith(
      expect.objectContaining({
        condition: current.condition,
        filters: { exclude_st: true },
        sortBy: "pct_desc",
        name: "强势突破",
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: "删除收藏 强势突破" }));
    expect(localStorage.getItem(FAVORITES_STORAGE_KEY)).toBe("[]");
    expect(screen.queryByRole("button", { name: "复跑收藏 强势突破" })).toBeNull();
  });

  it("无当前条件时禁用收藏按钮", () => {
    render(<TemplateGallery current={null} onApply={vi.fn()} />);
    expect((screen.getByRole("button", { name: "收藏当前方案" }) as HTMLButtonElement).disabled).toBe(true);
  });
});
