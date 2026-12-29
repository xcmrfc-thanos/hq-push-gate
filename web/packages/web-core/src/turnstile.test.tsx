import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { loadTurnstileScript, type TurnstileApi, TurnstileWidget } from "./turnstile";

type TurnstileWindow = { turnstile?: TurnstileApi };

function win(): TurnstileWindow {
  return window as unknown as TurnstileWindow;
}

beforeEach(() => {
  delete win().turnstile;
  document.getElementById("cf-turnstile-script")?.remove();
});

afterEach(() => {
  cleanup();
  delete win().turnstile;
  document.getElementById("cf-turnstile-script")?.remove();
  vi.restoreAllMocks();
});

describe("TurnstileWidget & loadTurnstileScript", () => {
  it("脚本加载失败时移除失败的 script 节点，再次重试可成功加载而不死锁", async () => {
    const firstAttempt = loadTurnstileScript();
    const firstScript = document.getElementById("cf-turnstile-script");
    expect(firstScript).not.toBeNull();
    firstScript?.dispatchEvent(new Event("error"));
    await expect(firstAttempt).rejects.toThrow(/Turnstile/);
    // 失败节点已被清理，避免后续重试挂死在失效元素上
    expect(document.getElementById("cf-turnstile-script")).toBeNull();

    const secondAttempt = loadTurnstileScript();
    const secondScript = document.getElementById("cf-turnstile-script");
    expect(secondScript).not.toBeNull();
    secondScript?.dispatchEvent(new Event("load"));
    await expect(secondAttempt).resolves.toBeUndefined();
  });

  it("按 theme 渲染 widget 并在 token 回调与卸载清理时正确工作", async () => {
    let capturedOpts: Record<string, unknown> | undefined;
    const remove = vi.fn();
    const api: TurnstileApi = {
      render: vi.fn((_el, opts) => {
        capturedOpts = opts as unknown as Record<string, unknown>;
        return "wid-1";
      }),
      remove,
    };
    win().turnstile = api;
    const onToken = vi.fn();
    const { unmount } = render(<TurnstileWidget siteKey="site-k" theme="dark" action="login" onToken={onToken} />);

    await waitFor(() => expect(api.render).toHaveBeenCalledTimes(1));
    expect(capturedOpts).toMatchObject({ sitekey: "site-k", theme: "dark", action: "login" });

    (capturedOpts?.callback as ((t: string) => void) | undefined)?.("tok-123");
    expect(onToken).toHaveBeenCalledWith("tok-123");

    unmount();
    expect(remove).toHaveBeenCalledWith("wid-1");
  });

  it("加载失败时展示可见兜底错误提示并触发 onError", async () => {
    const onToken = vi.fn();
    const onError = vi.fn();
    render(<TurnstileWidget siteKey="site-k" onToken={onToken} onError={onError} />);

    const script = document.getElementById("cf-turnstile-script");
    expect(script).not.toBeNull();
    script?.dispatchEvent(new Event("error"));

    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("人机校验加载失败"));
    expect(onError).toHaveBeenCalledTimes(1);
    expect(onToken).toHaveBeenCalledWith("");
  });
});
