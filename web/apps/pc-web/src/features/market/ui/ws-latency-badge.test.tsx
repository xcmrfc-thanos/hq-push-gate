import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { formatRtt, rttTagColor, WsLatencyBadge } from "./ws-latency-badge";

afterEach(() => cleanup());

describe("WsLatencyBadge", () => {
  it("格式化 RTT 与延迟色档，空值展示占位", () => {
    expect(formatRtt(null)).toBe("RTT —");
    expect(formatRtt(undefined)).toBe("RTT —");
    expect(formatRtt(Number.NaN)).toBe("RTT —");
    expect(formatRtt(0)).toBe("RTT 0ms");
    expect(formatRtt(42.6)).toBe("RTT 43ms");
    expect(rttTagColor(null)).toBe("default");
    expect(rttTagColor(80)).toBe("green");
    expect(rttTagColor(200)).toBe("gold");
    expect(rttTagColor(500)).toBe("red");
  });

  it("展示连接状态与延迟徽章", () => {
    const { container, rerender } = render(<WsLatencyBadge state="open" lastRttMs={42} />);
    expect(container.textContent).toContain("已连接");
    expect(container.textContent).toContain("RTT 42ms");
    expect(container.querySelector("[data-ws-state='open']")).toBeTruthy();
    expect(container.querySelector("[data-rtt-ms='42']")).toBeTruthy();

    rerender(<WsLatencyBadge state="closed" lastRttMs={null} />);
    expect(container.textContent).toContain("已断开");
    expect(container.textContent).toContain("RTT —");

    rerender(<WsLatencyBadge state="auth_expired" lastRttMs={320} />);
    expect(container.textContent).toContain("登录已过期");
    expect(container.textContent).toContain("RTT 320ms");
  });
});
