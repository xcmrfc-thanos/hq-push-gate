import { act, cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { downloadTextFile } from "./download";
import { useDebounce } from "./hooks/use-debounce";
import { createAppRuntime } from "./runtime";
import { createSessionStore } from "./session";
import { PctText } from "./ui/pct-text";
import { RequireAuth } from "./ui/require-auth";

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe("@hq/web-core 共享原语", () => {
  it("PctText 展示涨跌色值，缺值/NaN 显示占位符", () => {
    const { rerender } = render(<PctText value={3.25} />);
    expect(screen.getByText("+3.25%")).toBeTruthy();

    rerender(<PctText value={null} />);
    expect(screen.getByText("—")).toBeTruthy();

    rerender(<PctText value={Number.NaN} />);
    expect(screen.getByText("—")).toBeTruthy();
  });

  it("RequireAuth 未登录跳登录页，已登录渲染子路由", () => {
    const session = createSessionStore("test-require-auth");
    session.getState().clear();

    const { unmount } = render(
      <MemoryRouter initialEntries={["/rules?tab=1"]}>
        <Routes>
          <Route path="/login" element={<div>LOGIN_PAGE</div>} />
          <Route element={<RequireAuth session={session} />}>
            <Route path="/rules" element={<div>RULES_PAGE</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByText("LOGIN_PAGE")).toBeTruthy();
    unmount();

    session.getState().setSession({ userId: "u1", accessToken: "tok", refreshToken: "ref" });
    render(
      <MemoryRouter initialEntries={["/rules"]}>
        <Routes>
          <Route path="/login" element={<div>LOGIN_PAGE</div>} />
          <Route element={<RequireAuth session={session} />}>
            <Route path="/rules" element={<div>RULES_PAGE</div>} />
          </Route>
        </Routes>
      </MemoryRouter>,
    );
    expect(screen.getByText("RULES_PAGE")).toBeTruthy();
  });

  it("downloadTextFile 创建下载链接并清理", () => {
    const clickSpy = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    downloadTextFile("export.csv", "a,b\n1,2", "text/csv;charset=utf-8");
    expect(clickSpy).toHaveBeenCalledTimes(1);
    expect(document.querySelectorAll("a")).toHaveLength(0);
  });

  it("useDebounce 在 delayMs 后更新返回值", () => {
    vi.useFakeTimers();
    function Demo({ val }: { val: string }) {
      const debounced = useDebounce(val, 200);
      return <div data-testid="out">{debounced}</div>;
    }
    const { rerender } = render(<Demo val="a" />);
    expect(screen.getByTestId("out").textContent).toBe("a");
    rerender(<Demo val="ab" />);
    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(screen.getByTestId("out").textContent).toBe("a");
    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(screen.getByTestId("out").textContent).toBe("ab");
  });

  it("createAppRuntime 懒初始化实时层并暴露绑定 hooks", () => {
    const rt = createAppRuntime({ storageKey: "test-runtime", alertCap: 100 });
    expect(rt.session.getState().accessToken).toBeNull();
    expect(typeof rt.api.listRules).toBe("function");
    expect(typeof rt.queryClient.invalidateQueries).toBe("function");
    expect(rt.realtime.store.getState().connection).toBe("closed");
  });
});
