import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LoginPage } from "./login-page";

interface MockTurnstileOpts {
  sitekey: string;
  action?: string;
  theme?: string;
  callback?: (token: string) => void;
}

interface MockTurnstileApi {
  render: (el: HTMLElement, opts: MockTurnstileOpts) => string;
  remove: (id: string) => void;
}

const turnstileWindow = window as unknown as { turnstile?: MockTurnstileApi };

const mocks = vi.hoisted(() => ({
  login: vi.fn(async () => ({ user_id: "u1", access_token: "a", refresh_token: "r" })),
  register: vi.fn(async () => ({ user_id: "u2", access_token: "a", refresh_token: "r" })),
  setSession: vi.fn(),
}));

vi.mock("@/shared/api", () => ({
  api: { login: mocks.login, register: mocks.register },
  session: { getState: () => ({ setSession: mocks.setSession }) },
}));

function renderLogin() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/login"]}>
        <LoginPage />
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

describe("H5 LoginPage Turnstile", () => {
  afterEach(() => {
    cleanup();
    delete turnstileWindow.turnstile;
    document.getElementById("cf-turnstile-script")?.remove();
    vi.unstubAllEnvs();
    vi.clearAllMocks();
  });

  it("未配置 VITE_TURNSTILE_SITE_KEY 时不渲染校验组件且登录不被阻断", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "");
    const { container } = renderLogin();
    expect(container.querySelector(".turnstile-widget")).toBeNull();

    const username = container.querySelector('input[autocomplete="username"]') as HTMLInputElement;
    const password = container.querySelector('input[type="password"]') as HTMLInputElement;
    fireEvent.change(username, { target: { value: "alice" } });
    fireEvent.change(password, { target: { value: "secret1" } });
    const submit = [...container.querySelectorAll("button")].find((b) => b.textContent?.trim() === "登录");
    expect(submit).toBeTruthy();
    fireEvent.click(submit as HTMLButtonElement);

    await waitFor(() => expect(mocks.login).toHaveBeenCalledWith("alice", "secret1", undefined));
  });

  it("配置 site key 时渲染 Turnstile 并把 captchaToken 传给登录接口", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "site-key-x");
    let captured: MockTurnstileOpts | undefined;
    turnstileWindow.turnstile = {
      render: vi.fn((_el: HTMLElement, opts: MockTurnstileOpts) => {
        captured = opts;
        return "wid";
      }),
      remove: vi.fn(),
    };

    const { container } = renderLogin();
    await waitFor(() => expect(captured?.sitekey).toBe("site-key-x"));
    expect(captured?.theme).toBe("light");

    const username = container.querySelector('input[autocomplete="username"]') as HTMLInputElement;
    const password = container.querySelector('input[type="password"]') as HTMLInputElement;
    fireEvent.change(username, { target: { value: "bob" } });
    fireEvent.change(password, { target: { value: "secret1" } });
    const submit = [...container.querySelectorAll("button")].find((b) => b.textContent?.trim() === "登录");
    fireEvent.click(submit as HTMLButtonElement);
    // 未拿到 token 时不发起登录请求
    await waitFor(() => expect(mocks.login).not.toHaveBeenCalled());

    act(() => captured?.callback?.("captcha-token-xyz"));
    // 回调后状态更新需再触发一次提交
    fireEvent.click(submit as HTMLButtonElement);
    await waitFor(() => expect(mocks.login).toHaveBeenCalledWith("bob", "secret1", "captcha-token-xyz"));
  });
});
