import { cleanup, fireEvent, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { queryClient } from "@/shared/api/client";
import { useInternalToken } from "@/shared/api/token";
import { renderAdmin } from "@/shared/lib/test-utils";
import { TokenBox } from "./token-box";

describe("Admin TokenBox", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    useInternalToken.getState().clearToken();
  });

  it("invalidates all queries when saving a new X-Internal-Token", () => {
    const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries").mockResolvedValue();
    renderAdmin(<TokenBox />);

    fireEvent.change(screen.getByPlaceholderText("X-Internal-Token"), { target: { value: "  new-admin-token  " } });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));

    expect(useInternalToken.getState().token).toBe("new-admin-token");
    expect(invalidateSpy).toHaveBeenCalledTimes(1);
  });
});
