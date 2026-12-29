import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp, ConfigProvider } from "antd";
import zhCN from "antd/locale/zh_CN";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient } from "@/shared/api";
import { AccountPage, formatExpireTime } from "./account-page";

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ConfigProvider locale={zhCN}>
        <AntdApp>
          <MemoryRouter>
            <AccountPage />
          </MemoryRouter>
        </AntdApp>
      </ConfigProvider>
    </QueryClientProvider>,
  );
}

describe("formatExpireTime", () => {
  it("按 ISO 字符串或毫秒时间戳格式化，空值返回未设置", () => {
    expect(formatExpireTime(null)).toBe("未设置");
    expect(formatExpireTime(undefined)).toBe("未设置");
    expect(formatExpireTime("")).toBe("未设置");
    const iso = "2027-01-15T08:00:00.000Z";
    const ms = Date.parse(iso);
    expect(formatExpireTime(ms)).toBe(formatExpireTime(iso));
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

  it("展示套餐配额、支持导出数据，取消注销清空密码后再确认注销", async () => {
    const planSpy = vi.spyOn(api, "getPlan").mockResolvedValue({
      planType: "vip1",
      expireTime: "2027-01-15T08:00:00.000Z",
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

    // 打开注销弹窗输入密码后点击取消，再次打开应清空密码
    fireEvent.click(screen.getByRole("button", { name: "注销账号" }));
    const pwdInput = (await screen.findByPlaceholderText("当前密码")) as HTMLInputElement;
    fireEvent.change(pwdInput, { target: { value: "temp-pwd" } });
    expect(pwdInput.value).toBe("temp-pwd");
    fireEvent.click(screen.getByRole("button", { name: /取\s*消/ }));

    fireEvent.click(screen.getByRole("button", { name: "注销账号" }));
    const reopenedPwd = (await screen.findByPlaceholderText("当前密码")) as HTMLInputElement;
    expect(reopenedPwd.value).toBe("");

    fireEvent.change(reopenedPwd, { target: { value: "secret1" } });
    fireEvent.click(screen.getByRole("button", { name: "确认注销" }));
    await waitFor(() => expect(deleteSpy).toHaveBeenCalledWith("secret1"));
  });
});
