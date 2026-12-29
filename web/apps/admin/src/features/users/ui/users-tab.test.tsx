import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { UsersTab } from "./users-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin UsersTab", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders strict {items,total,limit,offset} page and disables/enables users with popconfirm", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string, opts?: { method?: string }) => {
      if (path === "/api/v1/admin/users" && !opts?.method) {
        return {
          items: [
            {
              id: "11111111-1111-1111-1111-111111111111",
              username: "alice",
              email: "a***@example.com",
              phone: "",
              status: 1,
              createdAt: 1_790_000_000_000,
            },
            {
              id: "22222222-2222-2222-2222-222222222222",
              username: "bob",
              email: "",
              phone: "138****0000",
              status: 0,
              createdAt: "2026-01-02T03:04:05Z",
            },
          ],
          total: 2,
          limit: 20,
          offset: 0,
        };
      }
      if (path.endsWith("/disable")) return { id: "11111111-1111-1111-1111-111111111111", status: 0 };
      if (path.endsWith("/enable")) return { id: "22222222-2222-2222-2222-222222222222", status: 1 };
      return null;
    });

    renderAdmin(<UsersTab />);
    expect(await screen.findByText("alice")).toBeTruthy();
    expect(screen.getByText("bob")).toBeTruthy();
    expect(screen.getByText("正常")).toBeTruthy();
    expect(screen.getByText("已禁用")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /禁\s*用/ }));
    fireEvent.click(await screen.findByRole("button", { name: "确认禁用" }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith(
        "/biz",
        "/api/v1/admin/users/11111111-1111-1111-1111-111111111111/disable",
        { method: "POST" },
      ),
    );

    fireEvent.click(screen.getByRole("button", { name: /启\s*用/ }));
    fireEvent.click(await screen.findByRole("button", { name: "确认启用" }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/biz", "/api/v1/admin/users/22222222-2222-2222-2222-222222222222/enable", {
        method: "POST",
      }),
    );
  });

  it("shows error Alert with retry button when users query fails", async () => {
    let fail = true;
    callMock.mockImplementation(async () => {
      if (fail) throw new Error("HTTP 500 internal error");
      return {
        items: [
          {
            id: "33333333-3333-3333-3333-333333333333",
            username: "carol",
            email: "c***@example.com",
            phone: "",
            status: 1,
            createdAt: 1_790_000_000_000,
          },
        ],
        total: 1,
        limit: 20,
        offset: 0,
      };
    });

    renderAdmin(<UsersTab />);
    expect(await screen.findByText("用户列表加载失败")).toBeTruthy();
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: /重\s*试/ }));
    expect(await screen.findByText("carol")).toBeTruthy();
  });
});
