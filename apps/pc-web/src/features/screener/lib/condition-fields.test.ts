import { describe, expect, it } from "vitest";
import { coerceEnumSelection, floatFieldBounds, toEnumSelectValue } from "./condition-fields";

describe("condition field helpers", () => {
  it("enum 回显把数字转字符串，提交时数字型枚举还原为整数", () => {
    expect(toEnumSelectValue(20)).toBe("20");
    expect(toEnumSelectValue(undefined)).toBeUndefined();
    expect(toEnumSelectValue("")).toBeUndefined();
    expect(coerceEnumSelection(["20", "60"], "60")).toBe(60);
    expect(coerceEnumSelection(["up", "down", "both"], "up")).toBe("up");
    expect(coerceEnumSelection(undefined, "x")).toBe("x");
  });

  it("PCT_CHANGE.threshold 限制 -100..100", () => {
    expect(floatFieldBounds("PCT_CHANGE", "threshold", { ne: 0, ale: 100 } as never)).toEqual({
      min: -100,
      max: 100,
    });
  });

  it("CONSEC_UP.days 强制整数 2..20", () => {
    expect(floatFieldBounds("CONSEC_UP", "days", { ge: 2, le: 20 })).toEqual({ min: 2, max: 20, precision: 0 });
  });

  it("其它数值字段沿用 schema 上下界（gt 作为最小值兜底）", () => {
    expect(floatFieldBounds("PRICE_ABOVE", "threshold", { gt: 0, le: 1000 })).toEqual({
      min: 0,
      max: 1000,
    });
  });
});
