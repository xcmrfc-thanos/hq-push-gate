import { ApiError } from "@hq/api-client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { App as AntdApp } from "antd";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api, session } from "@/shared/api";
import { LoginPage } from "./login-page";

function renderPage() {
  const queryClient = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <AntdApp>
        <MemoryRouter>
          <LoginPage />
        </MemoryRouter>
      </AntdApp>
    </QueryClientProvider>,
  );
}

describe("LoginPage", () => {
  beforeEach(() => {
    Object.defineProperty(window, "ResizeObserver", {
      configurable: true,
      value: class {
        observe() {}
        unobserve() {}
        disconnect() {}
      },
    });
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
    vi.unstubAllEnvs();
    vi.restoreAllMocks();
    delete (window as unknown as { turnstile?: unknown }).turnstile;
    session.getState().clear();
  });

  it("无 Turnstile key 时不阻断本机登录", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "");
    const loginSpy = vi.spyOn(api, "login").mockResolvedValue({
      user_id: "u1",
      access_token: "a",
      refresh_token: "r",
    });
    renderPage();

    expect(screen.getByText("智析平台 · hq-push-gate")).toBeTruthy();
    fireEvent.change(screen.getByPlaceholderText("username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByPlaceholderText("至少 6 位"), { target: { value: "secret1" } });
    fireEvent.click(screen.getByRole("button", { name: /提\s*交/ }));

    await waitFor(() => expect(loginSpy).toHaveBeenCalledWith("alice", "secret1"));
    expect(session.getState().accessToken).toBe("a");
  });

  it("配置 key 时渲染 Turnstile 传递 captchaToken，登录失败后保留账号密码并仅重挂 Turnstile", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "site-key");
    const renderMock = vi.fn(
      (_container: HTMLElement, _options: Record<string, unknown>) => `widget-${renderMock.mock.calls.length}`,
    );
    const removeMock = vi.fn();
    (window as unknown as { turnstile?: unknown }).turnstile = {
      render: renderMock,
      remove: removeMock,
      reset: vi.fn(),
    };
    const loginSpy = vi
      .spyOn(api, "login")
      .mockRejectedValueOnce(new ApiError(401, 40101, "invalid credentials"))
      .mockResolvedValueOnce({ user_id: "u1", access_token: "a", refresh_token: "r" });
    renderPage();

    await waitFor(() => expect(renderMock).toHaveBeenCalledTimes(1));
    const firstOpts = renderMock.mock.calls[0]?.[1] as unknown as { callback: (token: string) => void };
    const userInput = screen.getByPlaceholderText("username") as HTMLInputElement;
    const pwdInput = screen.getByPlaceholderText("至少 6 位") as HTMLInputElement;
    fireEvent.change(userInput, { target: { value: "alice" } });
    fireEvent.change(pwdInput, { target: { value: "secret1" } });
    act(() => firstOpts.callback("cap-token-1"));
    fireEvent.click(screen.getByRole("button", { name: /提\s*交/ }));

    await waitFor(() => expect(loginSpy).toHaveBeenCalledWith("alice", "secret1", "cap-token-1"));
    // 失败后重挂 Turnstile，但账号密码不被清空
    await waitFor(() => expect(renderMock).toHaveBeenCalledTimes(2));
    expect(userInput.value).toBe("alice");
    expect(pwdInput.value).toBe("secret1");
  });
});
