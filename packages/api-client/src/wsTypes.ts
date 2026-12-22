// WebSocket JSON 协议信封（docs/04 §7，与 packages/contract/wsproto 对齐）。

export type ClientMsg =
  | { type: "sub"; symbols?: string[]; channels?: string[] }
  | { type: "unsub"; symbols: string[] }
  | { type: "ping" }
  | { type: "ack"; deliveryId: string };

export interface ServerMsg {
  type: "pong" | "quote" | "kline" | "alert" | "sys" | "error";
  data?: unknown;
}

export interface SysData {
  code: string; // "drain" 等
}

/** 服务端 error 帧（docs/11 §2.3：{type:"error", data:{code,msg}}） */
export interface ErrorData {
  code: number;
  msg: string;
}

export type SocketState = "connecting" | "open" | "closed" | "auth_expired";
