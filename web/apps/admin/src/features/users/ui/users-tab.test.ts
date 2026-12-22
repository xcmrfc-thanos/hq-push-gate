import { describe, expect, it } from "vitest";
import { auditResultMessage } from "./users-tab";

describe("auditResultMessage", () => {
  it("includes audit log id when returned by server", () => {
    expect(auditResultMessage("禁用", "alice", { audit_id: 123 })).toContain("审计日志 #123");
    expect(auditResultMessage("启用", "bob", { auditLogId: "log-9" })).toContain("审计日志 #log-9");
  });

  it("falls back to confirmation text when response has no audit id", () => {
    expect(auditResultMessage("禁用", "alice", null)).toContain("已吊销全部登录态并写入审计日志");
    expect(auditResultMessage("启用", "bob", undefined)).toContain("已写入审计日志");
  });
});
