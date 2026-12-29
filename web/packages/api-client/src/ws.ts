// WebSocket 行情/告警客户端入口（实现按职责拆分于 ./ws/*）。
export { QuoteSocket, type QuoteSocketCallbacks, type QuoteSocketOptions } from "./ws/quote-socket";
