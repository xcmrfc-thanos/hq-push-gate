import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { LlmTab } from "./llm-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin LlmTab", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("renders providers and models, creates provider, and toggles status", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string, opts?: { method?: string }) => {
      if (path === "/internal/v1/llm/providers" && !opts?.method) {
        return {
          providers: [
            {
              id: "prov-uuid-001",
              name: "deepseek",
              base_url: "https://api.deepseek.com/v1",
              api_key: "sk-***123",
              extra: null,
              enabled: true,
            },
          ],
          models: [
            {
              id: "model-uuid-001",
              provider_id: "prov-uuid-001",
              model_id: "deepseek-chat",
              model_name: "DeepSeek Chat",
              model_type: "chat",
              weight: 2,
              max_tokens: 4096,
              enabled: false,
            },
          ],
        };
      }
      if (path === "/internal/v1/llm/providers" && opts?.method === "POST") return { id: "prov-uuid-002" };
      return null;
    });

    renderAdmin(<LlmTab />);
    expect(await screen.findByText("prov-uuid-001")).toBeTruthy();
    expect(screen.getByText("model-uuid-001")).toBeTruthy();
    expect(screen.getByText("DeepSeek Chat")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /停\s*用/ }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/llm/providers/prov-uuid-001", {
        method: "PUT",
        json: { enabled: false },
      }),
    );

    fireEvent.click(screen.getByRole("button", { name: /启\s*用/ }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/llm/models/model-uuid-001", {
        method: "PUT",
        json: { enabled: true },
      }),
    );

    fireEvent.change(screen.getByPlaceholderText("ark|siliconflow|qwen|deepseek"), { target: { value: "qwen" } });
    fireEvent.change(screen.getByPlaceholderText("https://.../v3"), {
      target: { value: "https://dashscope.example/v1" },
    });
    fireEvent.change(screen.getByPlaceholderText("API Key"), { target: { value: "sk-new" } });
    fireEvent.click(screen.getAllByRole("button", { name: /添\s*加/ })[0] as HTMLButtonElement);

    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/ai", "/internal/v1/llm/providers", {
        method: "POST",
        json: { name: "qwen", base_url: "https://dashscope.example/v1", api_key: "sk-new" },
      }),
    );
  });

  it("shows error Alert with retry button when catalog query fails", async () => {
    let fail = true;
    callMock.mockImplementation(async () => {
      if (fail) throw new Error("HTTP 500 boom");
      return {
        providers: [
          {
            id: "prov-recovered",
            name: "deepseek",
            base_url: "https://api.deepseek.com/v1",
            api_key: "sk-***",
            extra: null,
            enabled: true,
          },
        ],
        models: [],
      };
    });

    renderAdmin(<LlmTab />);
    expect(await screen.findByText("LLM 渠道目录加载失败")).toBeTruthy();
    fail = false;
    fireEvent.click(screen.getByRole("button", { name: /重\s*试/ }));
    expect(await screen.findByText("prov-recovered")).toBeTruthy();
  });
});
