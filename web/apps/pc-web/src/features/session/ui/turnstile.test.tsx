import { act, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { TurnstileWidget } from "./turnstile";

describe("TurnstileWidget", () => {
  afterEach(() => {
    vi.restoreAllMocks();
    delete (window as unknown as { turnstile?: unknown }).turnstile;
  });

  it("渲染 Turnstile 组件并把回调 token 交给上层", async () => {
    const renderMock = vi.fn(() => "widget-1");
    const removeMock = vi.fn();
    window.turnstile = { render: renderMock, remove: removeMock, reset: vi.fn() };
    const onToken = vi.fn();
    const { unmount } = render(<TurnstileWidget siteKey="site-key" onToken={onToken} />);

    await waitFor(() => expect(renderMock).toHaveBeenCalledTimes(1));
    const [container, options] = renderMock.mock.calls[0] as unknown as [
      HTMLElement,
      { sitekey: string; callback: (token: string) => void; "error-callback": () => void },
    ];
    expect(container.className).toContain("turnstile-widget");
    expect(options.sitekey).toBe("site-key");

    act(() => options.callback("cap-token"));
    expect(onToken).toHaveBeenCalledWith("cap-token");

    unmount();
    expect(removeMock).toHaveBeenCalledWith("widget-1");
  });
});
