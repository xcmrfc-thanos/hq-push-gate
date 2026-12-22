import { ApiError } from "@hq/api-client";
import { describe, expect, it } from "vitest";
import { errorMessage } from "./errors";

describe("errorMessage", () => {
  it("补齐 8 个错误码的中文映射", () => {
    const codes = [40103, 40300, 40301, 40902, 42901, 50300, 50311, 50312];
    for (const code of codes) {
      const msg = errorMessage(new ApiError(500, code, "raw server message"));
      expect(msg).not.toBe("raw server message");
      expect(msg).toMatch(/[\u4e00-\u9fff]/);
    }
  });

  it("保留既有映射与 overrides 优先级", () => {
    expect(errorMessage(new ApiError(401, 40101, "x"))).toBe("登录已过期，请重新登录");
    expect(errorMessage(new ApiError(401, 40101, "x"), { 40101: "账号或密码错误" })).toBe("账号或密码错误");
    expect(errorMessage(new ApiError(422, 42201, "x"))).toBe("条件不在白名单内或格式非法");
  });

  it("未知业务码回落 HTTP 状态文案", () => {
    expect(errorMessage(new ApiError(403, 40010, "x"))).toBe("没有权限执行该操作");
    expect(errorMessage(new ApiError(500, 40010, "x"))).toBe("服务暂不可用，请稍后重试");
    expect(errorMessage(new ApiError(429, 40010, "x"))).toBe("请求过于频繁，请稍后再试");
  });
});
