import { act, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PriceCell } from "./price-cell";

beforeEach(() => vi.useFakeTimers());
afterEach(() => vi.useRealTimers());

const cell = (c: HTMLElement) => c.querySelector(".price-cell") as HTMLElement;

describe("PriceCell", () => {
  it("连续同向上涨每次都重新闪烁，650ms 后复位", () => {
    const { container, rerender } = render(<PriceCell value={10} />);
    rerender(<PriceCell value={11} />);
    const first = cell(container);
    expect(first.className).toContain("flash-up");

    rerender(<PriceCell value={12} />);
    const second = cell(container);
    expect(second.className).toContain("flash-up");
    expect(second).not.toBe(first); // 节点重建 → 动画重新触发

    act(() => vi.advanceTimersByTime(700));
    expect(cell(container).className).not.toContain("flash");
  });

  it("下跌闪绿，价格不变不闪", () => {
    const { container, rerender } = render(<PriceCell value={10} />);
    rerender(<PriceCell value={10} />);
    expect(cell(container).className).not.toContain("flash");
    rerender(<PriceCell value={9} />);
    expect(cell(container).className).toContain("flash-down");
  });
});
