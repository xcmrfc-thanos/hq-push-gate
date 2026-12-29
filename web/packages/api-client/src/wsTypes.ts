// WebSocket JSON 协议信封（docs/architecture/03-data-and-contracts.md §7，与 packages/contract/wsproto 对齐）。

export type ClientMsg =
  | { type: "sub"; symbols?: string[]; channels?: string[] }
  | { type: "unsub"; symbols?: string[]; channels?: string[] }
  | { type: "ping"; data: { client_ts: number } }
  | { type: "ack"; deliveryId: string };

export interface SubAckData {
  action: "subscribe" | "unsubscribe" | string;
  count: number;
}

export interface PongData {
  client_ts?: number;
}

/** 周期 K 线闭合推送（与 packages/contract/wsproto.KlinePush 对齐） */
export interface KlinePush {
  symbol: string;
  period: number;
  begin_ts: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
  amount: number;
}

export interface ServerMsg {
  type: "pong" | "quote" | "kline" | "alert" | "sys" | "error" | "sub_ack";
  data?: unknown;
}

export interface SysData {
  code: string; // "drain" 等
}

/** 服务端 error 帧（docs/architecture/05-security-and-api.md §2.3：{type:"error", data:{code,msg}}） */
export interface ErrorData {
  code: number;
  msg: string;
}

export type SocketState = "connecting" | "open" | "closed" | "auth_expired";
