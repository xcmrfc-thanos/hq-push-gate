import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderAdmin } from "@/shared/lib/test-utils";
import { MailTab } from "./mail-tab";
import { SmsTab } from "./sms-tab";

const callMock = vi.hoisted(() => vi.fn());

vi.mock("@/shared/api/client", () => ({
  call: (...args: unknown[]) => callMock(...args),
}));

describe("Admin Channels tabs", () => {
  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("MailTab renders mail channels, saves SMTP config and sends test mail", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string, opts?: { method?: string }) => {
      if (path === "/internal/v1/channels" && !opts?.method) {
        return {
          items: [
            { id: "mail-uuid-001", channel: "mail", name: "default", enabled: true, config: { host: "smtp.qq.com" } },
            { id: "sms-uuid-001", channel: "sms", name: "default", enabled: false, config: { provider: "aliyun" } },
          ],
        };
      }
      if (path === "/internal/v1/channels/mail") return { id: "mail-uuid-001" };
      if (path === "/internal/v1/channels/mail/test") return { sent: true };
      return null;
    });

    renderAdmin(<MailTab />);
    expect(await screen.findByText("mail-uuid-001")).toBeTruthy();
    expect(screen.queryByText("sms-uuid-001")).toBeNull();

    fireEvent.change(screen.getByPlaceholderText("smtp.qq.com"), { target: { value: "smtp.163.com" } });
    fireEvent.change(screen.getByPlaceholderText("发信账号"), { target: { value: "bot@163.com" } });
    fireEvent.change(screen.getByPlaceholderText("密码/授权码"), { target: { value: "auth-code" } });
    fireEvent.change(screen.getByPlaceholderText("显示发件人"), { target: { value: "智析平台 <bot@163.com>" } });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));

    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/notify", "/internal/v1/channels/mail", {
        method: "PUT",
        json: expect.objectContaining({ host: "smtp.163.com", username: "bot@163.com", port: 465, enabled: true }),
      }),
    );

    fireEvent.change(screen.getByPlaceholderText("测试收件邮箱"), { target: { value: "ops@example.com" } });
    fireEvent.click(screen.getByRole("button", { name: "发送测试邮件" }));
    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/notify", "/internal/v1/channels/mail/test", {
        method: "POST",
        json: { to: "ops@example.com" },
        timeout: 20_000,
      }),
    );
  });

  it("SmsTab submits SMS config including optional endpoint without internal jargon", async () => {
    callMock.mockImplementation(async (_upstream: string, path: string, opts?: { method?: string }) => {
      if (path === "/internal/v1/channels" && !opts?.method) {
        return {
          items: [
            { id: "sms-uuid-001", channel: "sms", name: "default", enabled: true, config: { provider: "aliyun" } },
          ],
        };
      }
      if (path === "/internal/v1/channels/sms") return { id: "sms-uuid-001" };
      return null;
    });

    renderAdmin(<SmsTab />);
    expect(await screen.findByText("sms-uuid-001")).toBeTruthy();
    expect(document.body.textContent).not.toContain("U2 转正");

    fireEvent.change(screen.getByPlaceholderText("接入端点（可选）"), { target: { value: "https://dysms.example" } });
    fireEvent.change(screen.getByPlaceholderText("AccessKey ID"), { target: { value: "ak-id" } });
    fireEvent.change(screen.getByPlaceholderText("AccessKey Secret"), { target: { value: "ak-sec" } });
    fireEvent.change(screen.getByPlaceholderText("短信签名"), { target: { value: "智析平台" } });
    fireEvent.change(screen.getByPlaceholderText("模板 code"), { target: { value: "SMS_12345" } });
    fireEvent.click(screen.getByRole("button", { name: /保\s*存/ }));

    await waitFor(() =>
      expect(callMock).toHaveBeenCalledWith("/notify", "/internal/v1/channels/sms", {
        method: "PUT",
        json: expect.objectContaining({
          provider: "aliyun",
          endpoint: "https://dysms.example",
          ak_id: "ak-id",
          ak_secret: "ak-sec",
          sign: "智析平台",
          template: "SMS_12345",
          enabled: true,
        }),
      }),
    );
  });
});
