import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { CommerceTab } from "./commerce-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin CommerceTab", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("submits trimmed userId and planType without internal doc references", async () => {
    callMock.mockResolvedValue({ ok: true });
    renderAdmin(<CommerceTab />);
    expect(document.body.textContent).not.toContain("docs/10");

    fireEvent.change(screen.getByPlaceholderText("用户 UUID"), { target: { value: "  user-uuid-9  " } });
    fireEvent.click(screen.getByRole("button", { name: /发\s*放/ }));

    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/biz", "/api/v1/admin/commerce/grant", {
        method: "POST",
        json: { userId: "user-uuid-9", planType: "vip1", expireTime: undefined },
      }),
    );
  });

  it("shows error Alert with retry button when grant mutation fails", async () => {
    let fail = true;
    callMock.mockImplementation(async () => {
      if (fail) throw new Error("HTTP 500 grant failed");
      return { ok: true };
    });

    renderAdmin(<CommerceTab />);
    fireEvent.change(screen.getByPlaceholderText("用户 UUID"), { target: { value: "user-retry-1" } });
    fireEvent.click(screen.getByRole("button", { name: /发\s*放/ }));

    expect(await screen.findByText("套餐发放失败")).toBeTruthy();
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: /重\s*试/ }));
    await waitFor(() => expect(callMock).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.queryByText("套餐发放失败")).toBeNull());
  });
});
