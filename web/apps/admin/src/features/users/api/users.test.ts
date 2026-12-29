import { describe, expect, it } from "vitest";
import { buildUsersQuery } from "./users";

describe("admin users query builder", () => {
  it("builds strict query params and omits empty filters", () => {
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

  it("keeps page-2 offset and enabled status filter", () => {
    expect(buildUsersQuery({ keyword: "alice", status: "1", limit: 20, offset: 20 })).toEqual({
      keyword: "alice",
      status: "1",
      limit: "20",
      offset: "20",
    });
  });
});
