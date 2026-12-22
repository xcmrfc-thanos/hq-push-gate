import { act, cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TurnstileWidget, turnstileSiteKey } from "./turnstile";

type RenderOpts = Parameters<NonNullable<Window["turnstile"]>["render"]>[1];

describe("TurnstileWidget", () => {
  afterEach(() => {
    cleanup();
    delete window.turnstile;
    document.getElementById("cf-turnstile-script")?.remove();
    vi.unstubAllEnvs();
  });

  it("按 VITE_TURNSTILE_SITE_KEY 渲染并在回调中透传 token", async () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "  site-key-123  ");
    expect(turnstileSiteKey()).toBe("site-key-123");

    let captured: RenderOpts | undefined;
    const renderMock = vi.fn((_el: HTMLElement, opts: RenderOpts) => {
      captured = opts;
      return "wid-1";
    });
    const removeMock = vi.fn();
    window.turnstile = { render: renderMock, remove: removeMock };

    const onToken = vi.fn();
    const { unmount, findByText } = render(<TurnstileWidget siteKey="site-key-123" action="login" onToken={onToken} />);
    await act(async () => {
      await Promise.resolve();
    });

    expect(renderMock).toHaveBeenCalledTimes(1);
    expect(captured?.sitekey).toBe("site-key-123");
    expect(captured?.action).toBe("login");

    act(() => captured?.callback?.("tok-abc"));
    expect(onToken).toHaveBeenLastCalledWith("tok-abc");

    act(() => captured?.["expired-callback"]?.());
    expect(onToken).toHaveBeenLastCalledWith("");

    act(() => captured?.["error-callback"]?.());
    expect(await findByText("人机校验加载失败，请刷新页面重试")).toBeTruthy();

    unmount();
    expect(removeMock).toHaveBeenCalledWith("wid-1");
  });

  it("未配置 site key 时返回空串", () => {
    vi.stubEnv("VITE_TURNSTILE_SITE_KEY", "");
    expect(turnstileSiteKey()).toBe("");
  });
});
