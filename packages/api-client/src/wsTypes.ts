// WebSocket JSON 协议信封（docs/04 §7，与 packages/contract/wsproto 对齐）。

export type ClientMsg =
  | { type: "sub"; symbols?: string[]; channels?: string[] }
  | { type: "unsub"; symbols: string[] }
  | { type: "ping" }
  | { type: "ack"; deliveryId: string };

export interface ServerMsg {
  type: "pong" | "quote" | "kline" | "alert" | "sys";
  data?: unknown;
}

export interface SysData {
  code: string; // "drain" 等
}

export type SocketState = "connecting" | "open" | "closed";
