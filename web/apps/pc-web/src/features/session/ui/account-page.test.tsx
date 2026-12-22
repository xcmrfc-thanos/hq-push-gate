import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient } from "@/shared/api";
import { AccountPage, formatExpireTime } from "./account-page";

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <AntdApp>
        <MemoryRouter>
          <AccountPage />
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

describe("formatExpireTime", () => {
  it("兼容毫秒/秒时间戳与空值", () => {
    expect(formatExpireTime(null)).toBe("未设置");
    expect(formatExpireTime(0)).not.toBe("未设置");
    const ms = 1_800_000_000_000;
    expect(formatExpireTime(ms)).toBe(formatExpireTime(ms / 1000));
  });
});

describe("AccountPage", () => {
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

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("展示套餐配额并支持导出数据与注销账号", async () => {
    const planSpy = vi.spyOn(api, "getPlan").mockResolvedValue({
      planType: "vip1",
      expireTime: 1_800_000_000_000,
      h5MaxSub: 10,
      apiMaxSub: 5,
      allowSms: true,
      channelDefault: "webhook",
    });
    const exportSpy = vi.spyOn(api, "exportMyData").mockResolvedValue({ user: { id: "u1" } });
    const deleteSpy = vi.spyOn(api, "deleteAccount").mockResolvedValue({ deleted: true });
    vi.spyOn(queryClient, "clear").mockImplementation(() => {});
    vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:mock");
    vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});
    vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});

    renderPage();
    await waitFor(() => expect(planSpy).toHaveBeenCalled());
    expect(await screen.findByText("vip1")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "导出我的数据" }));
    await waitFor(() => expect(exportSpy).toHaveBeenCalled());
    await waitFor(() => expect(screen.getByText("个人数据已导出")).toBeTruthy());

    fireEvent.click(screen.getByRole("button", { name: "注销账号" }));
    const pwd = await screen.findByPlaceholderText("当前密码");
    fireEvent.change(pwd, { target: { value: "secret1" } });
    fireEvent.click(screen.getByRole("button", { name: "确认注销" }));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith("secret1"));
  });
});
