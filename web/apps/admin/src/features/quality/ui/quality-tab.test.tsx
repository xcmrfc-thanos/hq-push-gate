import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { QualityTab } from "./quality-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin QualityTab", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders delivery ACK rates and fewshot stats without internal jargon", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string) => {
      if (path === "/internal/v1/stats/delivery") {
        return {
          rules: [
            { rule_id: "rule-uuid-1", market: "A_SHARE", symbol: "600000", pending: 0, sent: 5, acked: 5, expired: 0 },
            { rule_id: "rule-uuid-2", market: "A_SHARE", symbol: "000001", pending: 0, sent: 9, acked: 1, expired: 0 },
            { rule_id: "rule-uuid-3", market: "HK", symbol: "00700", pending: 0, sent: 4, acked: 0, expired: 0 },
          ],
        };
      }
      if (path === "/internal/v1/fewshot/stats") {
        return { counts: { "ACTIVE:manual": 12 } };
      }
      return null;
    });

    renderAdmin(<QualityTab />);
    expect(await screen.findByText("rule-uuid-1")).toBeTruthy();
    expect(screen.getByText("50%")).toBeTruthy();
    expect(screen.getByText("10%")).toBeTruthy();
    expect(screen.getByText("0%")).toBeTruthy();
    expect(screen.getByText("ACTIVE:manual = 12")).toBeTruthy();
    expect(document.body.textContent).not.toContain("B27");
    expect(document.body.textContent).not.toContain("B28");
  });

  it("shows error Alert with retry button when delivery or fewshot stats fail", async () => {
    let fail = true;
    callMock.mockImplementation(async (_upstream: string, path: string) => {
      if (fail) throw new Error("HTTP 403 bad token");
      if (path === "/internal/v1/stats/delivery") {
        return {
          rules: [
            { rule_id: "rule-retry-1", market: "A_SHARE", symbol: "600000", pending: 0, sent: 2, acked: 2, expired: 0 },
          ],
        };
      }
      if (path === "/internal/v1/fewshot/stats") return { counts: { "ACTIVE:manual": 5 } };
      return null;
    });

    renderAdmin(<QualityTab />);
    expect(await screen.findByText("投递统计加载失败")).toBeTruthy();
    expect(await screen.findByText("示例语料统计加载失败")).toBeTruthy();
    fail = false;
    const retryButtons = screen.getAllByRole("button", { name: /重\s*试/ });
    fireEvent.click(retryButtons[0] as HTMLButtonElement);
    await waitFor(() => expect(screen.getByText("rule-retry-1")).toBeTruthy());
  });
});
