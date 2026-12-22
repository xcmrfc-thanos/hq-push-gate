import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, queryClient, realtime, session } from "@/shared/api";
import { TabLayout } from "./tab-layout";

function renderLayout(initial = "/quotes") {
  return render(
    <MemoryRouter initialEntries={[initial]}>
      <Routes>
        <Route path="/login" element={<div>LOGIN_PAGE</div>} />
        <Route path="/" element={<TabLayout />}>
          <Route index element={<div>HOME</div>} />
          <Route path="quotes" element={<div>QUOTES</div>} />
        </Route>
      </Routes>
    </MemoryRouter>,
  );
}

beforeEach(() => {
  session.getState().setSession({ userId: "u1", accessToken: "access-1", refreshToken: "refresh-1" });
});

afterEach(() => {
  cleanup();
  session.getState().clear();
  queryClient.clear();
  realtime.reset();
  document.body.innerHTML = "";
});

describe("h5 TabLayout", () => {
  it("登出先调用 api.logout，待其结束再清空本地 session", async () => {
    let resolveLogout: ((v: { logged_out: boolean }) => void) | undefined;
    const logoutSpy = vi.spyOn(api, "logout").mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveLogout = resolve;
        }),
    );
    renderLayout();
    fireEvent.click(screen.getByText("退出"));

    expect(logoutSpy).toHaveBeenCalledTimes(1);
    expect(session.getState().accessToken).toBe("access-1");

    act(() => resolveLogout?.({ logged_out: true }));
    await waitFor(() => expect(session.getState().accessToken).toBeNull());
  });

  it("登出接口失败时仍清空本地 session", async () => {
    vi.spyOn(api, "logout").mockRejectedValue(new Error("network"));
    renderLayout();
    fireEvent.click(screen.getByText("退出"));
    await waitFor(() => expect(session.getState().accessToken).toBeNull());
  });

  it("顶部渲染 WS 状态条并随连接状态更新", () => {
    realtime.store.setState({ connection: "open" });
    const { container } = renderLayout();
    const bar = container.querySelector("[data-ws-state]") as HTMLElement;
    expect(bar.dataset.wsState).toBe("open");
    expect(bar.textContent).toContain("实时行情已连接");

    act(() => realtime.store.setState({ connection: "connecting" }));
    expect(container.querySelector("[data-ws-state]")?.textContent).toContain("实时行情连接中");
  });

  it("auth_expired 时弹出重登引导，确认后清空会话并跳转登录页", async () => {
    const { container } = renderLayout();
    act(() => realtime.store.setState({ connection: "auth_expired" }));

    await waitFor(() => expect(document.body.textContent).toContain("登录已过期"));
    expect(container.querySelector("[data-ws-state]")?.textContent).toContain("登录已过期");

    fireEvent.click(screen.getByText("重新登录"));
    await waitFor(() => expect(session.getState().accessToken).toBeNull());
    await waitFor(() => expect(screen.getByText("LOGIN_PAGE")).toBeTruthy());
  });
});
