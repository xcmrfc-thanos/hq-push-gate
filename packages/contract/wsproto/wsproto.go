// Package wsproto 定义客户端 WebSocket JSON 协议（冻结契约见 docs/architecture/03-data-and-contracts.md）。
package wsproto

import "encoding/json"

// 消息类型常量。
const (
	TypeSub   = "sub"
	TypeUnsub = "unsub"
	TypePing  = "ping"
	TypePong  = "pong"
	TypeQuote = "quote"
	TypeKline = "kline"
	TypeAlert = "alert"
	TypeAck   = "ack"
	TypeSys   = "sys"
	TypeError = "error" // 非法帧/越权订阅错误帧（docs/architecture/05-security-and-api.md）
)

// ClientMsg 客户端上行消息帧。
type ClientMsg struct {
	Type    string   `json:"type"`
	Symbols []string `json:"symbols,omitempty"` // "A_SHARE:600000" 格式
	Channel []string `json:"channels,omitempty"`
	// Ack 确认的投递 ID。
	DeliveryID string `json:"deliveryId,omitempty"`
}

// ServerMsg 服务端下行消息统一信封。
type ServerMsg struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
}

// QuotePush 行情推送条目（{symbol,last,pct,vol,ts}）。
type QuotePush struct {
	Symbol string  `json:"symbol"` // "A_SHARE:600000"
	Last   float64 `json:"last"`
	Pct    float64 `json:"pct"` // 相对昨收涨跌幅百分比
	Vol    float64 `json:"vol"`
	TS     int64   `json:"ts"` // 毫秒时间戳
}

// AlertPush 告警推送条目（{deliveryId,eventId,ruleId,symbol,title,detail,ts}）。
type AlertPush struct {
	DeliveryID string `json:"deliveryId"`
	EventID    string `json:"eventId"`
	RuleID     string `json:"ruleId"`
	Symbol     string `json:"symbol"`
	Title      string `json:"title"`
	Detail     string `json:"detail"`
	TS         int64  `json:"ts"`
}

// KlinePush 周期 K 线闭合推送（字段对齐 proto Kline）。
type KlinePush struct {
	Symbol  string  `json:"symbol"`   // "A_SHARE:600000"
	Period  int32   `json:"period"`   // 分钟：1/5/15/30/60/1440（亚分钟留待契约扩展）
	BeginTS int64   `json:"begin_ts"` // 窗口起始毫秒
	Open    float64 `json:"open"`
	High    float64 `json:"high"`
	Low     float64 `json:"low"`
	Close   float64 `json:"close"`
	Volume  float64 `json:"volume"`
	Amount  float64 `json:"amount"`
}

// SysData 系统通知（如缩容 drain 引导重连）。
type SysData struct {
	Code string `json:"code"`
}

// ErrorData 错误提示帧（{type:"error", data:{code,msg}}，见 docs/architecture/05-security-and-api.md）。
type ErrorData struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

// Encode 服务端消息编码（单次结构体 json.Marshal，减少高频行情帧的中间分配）。
func Encode(typ string, data any) ([]byte, error) {
	return json.Marshal(struct {
		Type string `json:"type"`
		Data any    `json:"data,omitempty"`
	}{Type: typ, Data: data})
}
