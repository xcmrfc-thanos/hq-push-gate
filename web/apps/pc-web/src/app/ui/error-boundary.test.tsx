import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ErrorBoundary } from "./error-boundary";

function Boom({ shouldThrow }: { shouldThrow: boolean }) {
  if (shouldThrow) throw new Error("render boom");
  return <div>正常内容</div>;
}

describe("ErrorBoundary", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
  });

  it("捕获子树渲染异常并展示可恢复错误页，点击重试后恢复", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    let broken = true;
    const { rerender } = render(
      <ErrorBoundary>
        <Boom shouldThrow={broken} />
      </ErrorBoundary>,
    );

    expect(screen.getByText("页面渲染异常")).toBeTruthy();

    broken = false;
    rerender(
      <ErrorBoundary>
        <Boom shouldThrow={broken} />
      </ErrorBoundary>,
    );
    fireEvent.click(screen.getByRole("button", { name: /重\s*试/ }));
    expect(screen.getByText("正常内容")).toBeTruthy();
  });
});
