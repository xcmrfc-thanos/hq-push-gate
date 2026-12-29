import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { FewshotTab } from "./fewshot-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin FewshotTab", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders Chinese status/action buttons, approves/rejects samples, and edits condition", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string, opts?: { method?: string }) => {
      if (path.startsWith("/internal/v1/fewshot/stats")) {
        return { counts: { "PENDING:auto": 1, "ACTIVE:manual": 3 } };
      }
      if (path.startsWith("/internal/v1/fewshot") && !opts?.method) {
        return {
          samples: [
            {
              id: "fs-uuid-001",
              question: "涨幅大于5%的股票",
              condition_json: null,
              source: "auto",
              status: "PENDING",
              hit_count: 4,
              created_at: "2026-01-02T00:00:00Z",
            },
          ],
        };
      }
      return null;
    });

    renderAdmin(<FewshotTab />);
    expect(await screen.findByText("fs-uuid-001")).toBeTruthy();
    expect(screen.getByText("待审核")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "ACTIVE" })).toBeNull();
    expect(screen.queryByRole("button", { name: "REJECT" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /启\s*用/ }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/fewshot/fs-uuid-001", {
        method: "PATCH",
        json: { status: "ACTIVE" },
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: /驳\s*回/ }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/fewshot/fs-uuid-001", {
        method: "PATCH",
        json: { status: "REJECTED" },
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: "补条件" }));
    fireEvent.change(screen.getByPlaceholderText('{"type":"PCT_CHANGE","threshold":5,"direction":"up"}'), {
      target: { value: '{"type":"PCT_CHANGE","threshold":5,"direction":"up"}' },
    });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/fewshot/fs-uuid-001", {
        method: "PATCH",
        json: { condition_json: '{"type":"PCT_CHANGE","threshold":5,"direction":"up"}' },
      }),
    );
  });

  it("shows error Alerts with retry button when samples or stats fail", async () => {
    let fail = true;
    callMock.mockImplementation(async (_upstream: string, path: string) => {
      if (fail) throw new Error("HTTP 401 unauthorized");
      if (path.startsWith("/internal/v1/fewshot/stats")) return { counts: { "ACTIVE:manual": 2 } };
      return {
        samples: [
          {
            id: "fs-recovered",
            question: "均线多头",
            condition_json: '{"type":"MA_BULL"}',
            source: "manual",
            status: "ACTIVE",
            hit_count: 1,
            created_at: "2026-01-02T00:00:00Z",
          },
        ],
      };
    });

    renderAdmin(<FewshotTab />);
    expect(await screen.findByText("示例语料统计加载失败")).toBeTruthy();
    expect(await screen.findByText("示例语料列表加载失败")).toBeTruthy();
    fail = false;
    const retries = screen.getAllByRole("button", { name: /重\s*试/ });
    fireEvent.click(retries[retries.length - 1] as HTMLButtonElement);
    expect(await screen.findByText("fs-recovered")).toBeTruthy();
  });
});
