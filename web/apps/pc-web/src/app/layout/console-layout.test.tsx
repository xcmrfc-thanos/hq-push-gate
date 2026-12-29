import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient, realtime, session } from "@/shared/api";
import { ConsoleLayout } from "./console-layout";

function renderLayout() {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <AntdApp>
        <MemoryRouter initialEntries={["/"]}>
          <Routes>
            <Route path="/" element={<ConsoleLayout />}>
              <Route index element={<div>content</div>} />
            </Route>
            <Route path="/login" element={<div>login-page</div>} />
          </Routes>
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

describe("ConsoleLayout 登出与会话过期提示", () => {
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
    Object.defineProperty(window, "ResizeObserver", {
      configurable: true,
      value: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
    realtime.store.setState({ connection: "open" });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    realtime.store.setState({ connection: "closed" });
    session.getState().clear();
  });

  it("先调用服务端 logout 再清理本地会话与查询缓存", async () => {
    session.getState().setSession({ userId: "u1", accessToken: "a", refreshToken: "r" });
    const logoutSpy = vi.spyOn(api, "logout").mockResolvedValue({ logged_out: true });
    const clearSpy = vi.spyOn(queryClient, "clear");

    renderLayout();

    fireEvent.click(screen.getByText("退出登录"));
    await waitFor(() => expect(logoutSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(session.getState().accessToken).toBeNull());
    expect(clearSpy).toHaveBeenCalled();
  });

  it("连接进入 auth_expired 时弹出重新登录弹窗，点击后清理会话并跳转登录页", async () => {
    session.getState().setSession({ userId: "u1", accessToken: "a", refreshToken: "r" });
    const clearSpy = vi.spyOn(queryClient, "clear");

    renderLayout();

    act(() => {
      realtime.store.setState({ connection: "auth_expired" });
    });

    expect(await screen.findByText("登录已过期")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "重新登录" }));

    await waitFor(() => expect(session.getState().accessToken).toBeNull());
    expect(clearSpy).toHaveBeenCalled();
    expect(await screen.findByText("login-page")).toBeTruthy();
  });
});
