import type { ScreenFilters } from "@hq/shared";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { FilterPanel } from "./filter-panel";

function Harness({ initial = {} }: { initial?: ScreenFilters }) {
  const [value, setValue] = useState<ScreenFilters>(initial);
  return (
    <>
      <FilterPanel value={value} onChange={setValue} />
      <output data-testid="filters">{JSON.stringify(value)}</output>
    </>
  );
}

const currentFilters = (): ScreenFilters => JSON.parse(screen.getByTestId("filters").textContent || "{}");

describe("FilterPanel 可视化筛选栏", () => {
  beforeEach(() => {
    Object.defineProperty(window, "matchMedia", {
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    });
  });

  afterEach(() => cleanup());

  it("排除 ST、板块多选与数值区间改动实时回传，并支持回显", () => {
    render(<Harness initial={{ pe_min: 10 }} />);
    expect((screen.getByLabelText("PE 下限") as HTMLInputElement).value).toBe("10");

    fireEvent.click(screen.getByRole("switch", { name: "排除 ST / *ST" }));
    expect(currentFilters().exclude_st).toBe(true);

    fireEvent.click(screen.getByLabelText("主板"));
    fireEvent.click(screen.getByLabelText("创业板"));
    expect(currentFilters().boards).toEqual(["MAIN", "CHINEXT"]);

    const peMax = screen.getByLabelText("PE 上限");
    fireEvent.change(peMax, { target: { value: "25" } });
    expect(currentFilters().pe_max).toBe(25);

    fireEvent.click(screen.getByRole("switch", { name: "排除 ST / *ST" }));
    expect(currentFilters().exclude_st).toBeUndefined();
  });

  it("折叠按钮收起/展开筛选内容", () => {
    render(<Harness />);
    expect(screen.queryByLabelText("PE 下限")).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "收起筛选栏" }));
    expect(screen.queryByLabelText("PE 下限")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "展开筛选栏" }));
    expect(screen.queryByLabelText("PE 下限")).not.toBeNull();
  });
});
