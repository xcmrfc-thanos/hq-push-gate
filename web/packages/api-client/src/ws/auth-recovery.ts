// WS 鉴权失败检测与受控恢复状态机（防 401 紧循环，区分断网与认证失效）。
import type { ErrorData } from "../wsTypes";

/** 服务端在 2s 内关闭视为疑似鉴权失败，连续 2 次触发换票/刷新 */
export const AUTH_CLOSE_WINDOW_MS = 2000;
/** 连续认证恢复上限：超过后停止自动重连并提示重新登录，避免 401 帧/快速断线紧循环 */
export const MAX_AUTH_RECOVERIES = 3;

export type AuthRecoveryTrigger = "rapid-close" | "error-frame";

export type AuthRecoveryOutcome =
  | { kind: "cancelled" }
  | { kind: "transient" }
  | { kind: "reconnect_now"; token: string }
  | { kind: "reconnect_backoff"; token: string; minAttempt: number }
  | { kind: "expired" };

export function isAuthErrorFrame(err: ErrorData): boolean {
  if (err.code === 401 || (err.code >= 40100 && err.code < 40200)) return true;
  return /unauthori[sz]ed|invalid or expired ticket|invalid token|token (?:expired|invalid)/i.test(err.msg ?? "");
}

export class AuthRecovery {
  private rapidCloseCount = 0;
  private retries = 0;
  private recovering = false;

  get isRecovering(): boolean {
    return this.recovering;
  }

  resetAll(): void {
    this.recovering = false;
    this.retries = 0;
    this.rapidCloseCount = 0;
  }

  resetRetries(): void {
    this.retries = 0;
  }

  resetRapidClose(): void {
    this.rapidCloseCount = 0;
  }

  /** 记录一次连接关闭，返回是否达到连续快速断线阈值（2 次）。 */
  recordClose(elapsedMs: number, online: boolean): boolean {
    const rapid = elapsedMs < AUTH_CLOSE_WINDOW_MS;
    if (rapid && !online) {
      this.rapidCloseCount = 0;
      return false;
    }
    this.rapidCloseCount = rapid ? this.rapidCloseCount + 1 : 0;
    return this.rapidCloseCount >= 2;
  }

  /**
   * 执行一次认证恢复：
   * - 超过 MAX_AUTH_RECOVERIES 直接返回 expired；
   * - onAuthFailure 抛异常视为临时网络故障（回滚 retries 计数，交由普通退避重连）；
   * - onAuthFailure 返回 null 确认认证失效（expired）；
   * - 返回新 token 时：首次 rapid-close 立即重连，其余情况按指数退避重连避免 0ms 紧循环。
   */
  async recover(
    trigger: AuthRecoveryTrigger,
    onAuthFailure: (() => Promise<string | null>) | undefined,
    isCancelled: () => boolean,
  ): Promise<AuthRecoveryOutcome> {
    if (this.recovering || isCancelled()) return { kind: "cancelled" };
    this.retries++;
    if (this.retries > MAX_AUTH_RECOVERIES) {
      return { kind: "expired" };
    }
    this.recovering = true;
    let next: string | null = null;
    let transientFailure = false;
    try {
      next = onAuthFailure ? await onAuthFailure() : null;
    } catch {
      transientFailure = true;
    }
    this.recovering = false;
    if (isCancelled()) return { kind: "cancelled" };
    if (transientFailure) {
      this.retries = Math.max(0, this.retries - 1);
      this.rapidCloseCount = 0;
      return { kind: "transient" };
    }
    if (next) {
      this.rapidCloseCount = 0;
      if (trigger === "rapid-close" && this.retries <= 1) {
        return { kind: "reconnect_now", token: next };
      }
      return { kind: "reconnect_backoff", token: next, minAttempt: this.retries };
    }
    return { kind: "expired" };
  }
}
