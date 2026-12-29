// Package domain 定义行情领域模型与标准化校验规则，不依赖 Kafka、Redis 与 Web 框架。
package domain

import (
	"fmt"
	"math"
	"strings"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
)

// Market 表示市场枚举，数值与 protobuf 契约 hqv1.Market 保持一致（规范见 docs/architecture/03-data-and-contracts.md）。
type Market int32

// 支持的市场常量。
const (
	// MarketAShare 中国 A 股市场。
	MarketAShare Market = 0
	// MarketHK 中国香港股票市场。
	MarketHK Market = 1
	// MarketUS 美国股票市场。
	MarketUS Market = 2
	// MarketCrypto 加密货币市场。
	MarketCrypto Market = 3
)

var marketByName = map[string]Market{
	"A_SHARE": MarketAShare,
	"HK":      MarketHK,
	"US":      MarketUS,
	"CRYPTO":  MarketCrypto,
}

// ParseMarket 由市场名称字符串解析对应的 Market 枚举。
func ParseMarket(s string) (Market, error) {
	m, ok := marketByName[strings.ToUpper(strings.TrimSpace(s))]
	if !ok {
		return 0, fmt.Errorf("unknown market %q", s)
	}
	return m, nil
}

// String 返回市场枚举的标准大写名称（O(1) 分支映射）。
func (m Market) String() string {
	switch m {
	case MarketAShare:
		return "A_SHARE"
	case MarketHK:
		return "HK"
	case MarketUS:
		return "US"
	case MarketCrypto:
		return "CRYPTO"
	default:
		return "UNKNOWN"
	}
}

// Tick 表示标准化行情快照（全链路统一携带 market 与 symbol）。
type Tick struct {
	Market      Market  `json:"market"`
	Symbol      string  `json:"symbol"`
	TraceId     string  `json:"trace_id,omitempty"`
	Exchange    string  `json:"exchange"`
	TimestampMS int64   `json:"timestamp_ms"`
	LastPrice   float64 `json:"last_price"`
	Open        float64 `json:"open"`
	High        float64 `json:"high"`
	Low         float64 `json:"low"`
	PreClose    float64 `json:"pre_close"`
	Volume      float64 `json:"volume"`
	Amount      float64 `json:"amount"`
}

// Validate 执行标准化校验：检查市场合法性与浮点有限性，归一化 symbol 为大写，补齐缺失时间戳。
func (t *Tick) Validate() error {
	if _, ok := hqv1.Market_name[int32(t.Market)]; !ok {
		return fmt.Errorf("invalid market %d", t.Market)
	}
	if !isFinite(t.LastPrice) {
		return fmt.Errorf("last_price must be finite")
	}
	if !isFinite(t.Open) {
		return fmt.Errorf("open must be finite")
	}
	if !isFinite(t.High) {
		return fmt.Errorf("high must be finite")
	}
	if !isFinite(t.Low) {
		return fmt.Errorf("low must be finite")
	}
	if !isFinite(t.PreClose) {
		return fmt.Errorf("pre_close must be finite")
	}
	if !isFinite(t.Volume) {
		return fmt.Errorf("volume must be finite")
	}
	if !isFinite(t.Amount) {
		return fmt.Errorf("amount must be finite")
	}
	t.Symbol = strings.ToUpper(strings.TrimSpace(t.Symbol))
	if t.Symbol == "" {
		return fmt.Errorf("symbol required")
	}
	if t.TimestampMS <= 0 {
		t.TimestampMS = time.Now().UnixMilli()
	}
	if t.LastPrice <= 0 {
		return fmt.Errorf("last_price must be positive")
	}
	return nil
}

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Key 返回 Kafka 分区键 "market:symbol"。
func (t *Tick) Key() string { return t.Market.String() + ":" + t.Symbol }
