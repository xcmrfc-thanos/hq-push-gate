import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useInternalToken } from "@/shared/api/token";
import { App } from "./app";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", async () => {
  const actual = await vi.importActual<typeof import("@/shared/api/client")>("@/shared/api/client");
  return {
    ...actual,
    call: (...args: unknown[]) => callMock(...args),
  };
});

describe("Admin App lazy tabs", () => {
  beforeEach(() => {
    window.history.pushState({}, "", "/mail");
    useInternalToken.getState().setToken("test-token");
    callMock.mockImplementation(async (_upstream: string, path: string) => {
      if (path === "/internal/v1/metrics/overview") {
        return { ticks_per_min: 100, klines_24h: 200, users: 10, rules_active: 5 };
      }
      if (path === "/internal/v1/channels") {
        return {
          items: [{ id: "mail-lazy-1", channel: "mail", name: "default", enabled: true, config: {} }],
        };
      }
      if (path === "/internal/v1/llm/providers") {
        return {
          providers: [
            {
              id: "prov-lazy-1",
              name: "deepseek",
              base_url: "https://api.deepseek.com/v1",
              api_key: "sk-***",
              extra: null,
              enabled: true,
            },
          ],
          models: [],
        };
      }
      return null;
    });
  });

  afterEach(() => {
    cleanup();
    useInternalToken.getState().clearToken();
    vi.clearAllMocks();
  });

  it("lazily renders mail and llm tabs via Suspense", async () => {
    render(<App />);
    expect(await screen.findByText("mail-lazy-1")).toBeTruthy();

    fireEvent.click(screen.getByText("LLM 渠道"));
    expect(await screen.findByText("prov-lazy-1")).toBeTruthy();
  });
});
