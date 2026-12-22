import { describe, expect, it } from "vitest";
import { buildUsersQuery, normalizeUser, normalizeUserStatus, normalizeUsersPage } from "./users";

describe("admin users api normalization", () => {
  it("normalizes status variants to 0/1", () => {
    expect(normalizeUserStatus(1)).toBe(1);
    expect(normalizeUserStatus(0)).toBe(0);
    expect(normalizeUserStatus("active")).toBe(1);
    expect(normalizeUserStatus("disabled")).toBe(0);
    expect(normalizeUserStatus("0")).toBe(0);
    expect(normalizeUserStatus(true)).toBe(1);
    expect(normalizeUserStatus(false)).toBe(0);
  });

  it("normalizes user fields with snake_case/camelCase fallbacks", () => {
    const u = normalizeUser({
      id: "u-1",
      username: "alice",
      email: "a@example.com",
      role: "ADMIN",
      status: 0,
      plan_type: "vip2",
      created_at: 1_790_000_000_000,
      last_login_at: "2026-01-02T03:04:05Z",
    });
    expect(u).toMatchObject({
      id: "u-1",
      username: "alice",
      email: "a@example.com",
      role: "ADMIN",
      status: 0,
      planType: "vip2",
      createdAt: 1_790_000_000_000,
      lastLoginAt: "2026-01-02T03:04:05Z",
    });
  });

  it("accepts {items,total}, {users,total} and bare arrays", () => {
    expect(normalizeUsersPage({ items: [{ id: "u1" }], total: 42 })).toMatchObject({
      total: 42,
      items: [{ id: "u1", status: 1, role: "USER" }],
    });
    expect(normalizeUsersPage({ users: [{ user_id: "u2", status: 0 }], total_count: 2 })).toMatchObject({
      total: 2,
      items: [{ id: "u2", status: 0 }],
    });
    expect(normalizeUsersPage([{ id: "u3" }])).toMatchObject({ total: 1, items: [{ id: "u3" }] });
    expect(normalizeUsersPage(null)).toEqual({ items: [], total: 0 });
  });

  it("builds frozen query params and omits empty filters", () => {
    expect(buildUsersQuery({ keyword: "  alice ", status: "0", limit: 20, offset: 40 })).toEqual({
      keyword: "alice",
      status: "0",
      limit: "20",
      offset: "40",
    });
    expect(buildUsersQuery({ keyword: "   ", status: "", limit: 20, offset: 0 })).toEqual({
      limit: "20",
      offset: "0",
    });
  });
});
