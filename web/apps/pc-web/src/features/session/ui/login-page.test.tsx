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

    fireEvent.change(screen.getByPlaceholderText("username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByPlaceholderText("至少 6 位"), { target: { value: "secret1" } });
    fireEvent.click(screen.getByRole("button", { name: /提\s*交/ }));

    await waitFor(() => expect(loginSpy).toHaveBeenCalledWith("alice", "secret1"));
    expect(session.getState().accessToken).toBe("a");
  });

  it("配置 key 时渲染 Turnstile 并传递 captchaToken", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "site-key");
    const renderMock = vi.fn((_container: HTMLElement, _options: Record<string, unknown>) => "widget-1");
    window.turnstile = { render: renderMock, remove: vi.fn(), reset: vi.fn() };
    const loginSpy = vi.spyOn(api, "login").mockResolvedValue({
      user_id: "u1",
      access_token: "a",
      refresh_token: "r",
    });
    renderPage();

    await waitFor(() => expect(renderMock).toHaveBeenCalledTimes(1));
    const options = renderMock.mock.calls[0]?.[1] as unknown as { callback: (token: string) => void };
    fireEvent.change(screen.getByPlaceholderText("username"), { target: { value: "alice" } });
    fireEvent.change(screen.getByPlaceholderText("至少 6 位"), { target: { value: "secret1" } });
    act(() => options.callback("cap-token"));
    fireEvent.click(screen.getByRole("button", { name: /提\s*交/ }));

    await waitFor(() => expect(loginSpy).toHaveBeenCalledWith("alice", "secret1", "cap-token"));
  });
});
