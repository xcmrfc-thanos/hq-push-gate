import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient, session } from "@/shared/api";
import { ConsoleLayout } from "./console-layout";

describe("ConsoleLayout 登出", () => {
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
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    session.getState().clear();
  });

  it("先调用服务端 logout 再清理本地会话与查询缓存", async () => {
    session.getState().setSession({ userId: "u1", accessToken: "a", refreshToken: "r" });
    const logoutSpy = vi.spyOn(api, "logout").mockResolvedValue({ logged_out: true });
    const clearSpy = vi.spyOn(queryClient, "clear");

    render(
      <QueryClientProvider client={new QueryClient()}>
        <AntdApp>
          <MemoryRouter initialEntries={["/"]}>
            <Routes>
              <Route path="/" element={<ConsoleLayout />}>
                <Route index element={<div>content</div>} />
              </Route>
            </Routes>
          </MemoryRouter>
        </AntdApp>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByText("退出登录"));
    await waitFor(() => expect(logoutSpy).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(session.getState().accessToken).toBeNull());
    expect(clearSpy).toHaveBeenCalled();
  });
});
