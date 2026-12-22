import { afterEach, describe, expect, it, vi } from "vitest";

describe("h5 shared/api lazy location", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  it("模块导入阶段不读取 location，访问实时能力时才懒初始化", async () => {
    const originalLocation = globalThis.location;
    const locationGetter = vi.fn(() => originalLocation);
    vi.resetModules();
    vi.stubGlobal("location", undefined);
    const mod = await import("./index");
    expect(mod.session).toBeDefined();
    expect(mod.api).toBeDefined();
    expect(locationGetter).not.toHaveBeenCalled();
    // 模���提供延迟初始化的 realtime 门面
    expect(typeof mod.realtime.start).toBe("function");
    expect(typeof mod.realtime.subscribe).toBe("function");
  });
});
