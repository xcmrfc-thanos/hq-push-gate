import { afterEach, describe, expect, it, vi } from "vitest";
import { useInternalToken } from "./token";

describe("useInternalToken safe localStorage", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    useInternalToken.getState().clearToken();
  });

  it("saves and clears token normally", () => {
    useInternalToken.getState().setToken("secret-tok");
    expect(useInternalToken.getState().token).toBe("secret-tok");
    expect(localStorage.getItem("hq-admin-token")).toBe("secret-tok");

    useInternalToken.getState().clearToken();
    expect(useInternalToken.getState().token).toBe("");
    expect(localStorage.getItem("hq-admin-token")).toBeNull();
  });

  it("does not throw when localStorage access fails", () => {
    vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("QuotaExceededError");
    });
    vi.spyOn(Storage.prototype, "removeItem").mockImplementation(() => {
      throw new Error("SecurityError");
    });

    expect(() => useInternalToken.getState().setToken("mem-tok")).not.toThrow();
    expect(useInternalToken.getState().token).toBe("mem-tok");
    expect(() => useInternalToken.getState().clearToken()).not.toThrow();
    expect(useInternalToken.getState().token).toBe("");
  });
});
