// REST 统一响应信封契约（docs/04 §6）。

/** 统一响应信封（{code, msg, data}） */
export interface ApiEnvelope<T> {
  code: number;
  msg: string;
  data?: T;
}
