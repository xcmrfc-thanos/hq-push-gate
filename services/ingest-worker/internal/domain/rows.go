// Package domain 定义 ingest-worker 落库行领域模型，不依赖 ClickHouse、Doris 与 Kafka。
package domain

// TickRow 表示 ClickHouse tick_local 明细行。
type TickRow struct {
	Market, Symbol                                       string
	TSMS                                                 int64
	LastPrice, Open, High, Low, PreClose, Volume, Amount float64
}

// KlineRow 表示 ClickHouse kline_local K 线明细行。
type KlineRow struct {
	Market, Symbol         string
	PeriodMin              uint16
	BeginTS                int64
	Open, High, Low, Close float64
	Volume, Amount         float64
}

// AlertEventRow 表示 Doris alert_event_detail 告警归档行。
type AlertEventRow struct {
	EventID    string
	RuleID     string
	Version    int64
	Market     string
	Symbol     string
	Title      string
	DetailJSON string
	TriggerTS  int64
}
