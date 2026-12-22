import { afterEach, describe, expect, it, vi } from "vitest";
import { downloadCsv } from "./csv-export";

describe("downloadCsv", () => {
  afterEach(() => vi.restoreAllMocks());

  it("创建 Blob URL 并触发隐藏 a 标签下载后回收 URL", () => {
    const createSpy = vi.fn().mockReturnValue("blob:mock");
    const revokeSpy = vi.fn();
    Object.defineProperty(URL, "createObjectURL", { configurable: true, value: createSpy });
    Object.defineProperty(URL, "revokeObjectURL", { configurable: true, value: revokeSpy });
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    downloadCsv("screen.csv", "\uFEFF代码\n600519");

    expect(createSpy).toHaveBeenCalledTimes(1);
    expect(clickSpy).toHaveBeenCalledTimes(1);
    expect(revokeSpy).toHaveBeenCalledWith("blob:mock");
  });
});
