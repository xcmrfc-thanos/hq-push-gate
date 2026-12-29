// Package domain 定义 quote-push 领域键规则与涨跌幅计算，不依赖 Kafka、Redis 与 Web 框架。
package domain

import hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

// SymbolKey 返回行情路由键 "market:symbol"。
func SymbolKey(m hqv1.Market, symbol string) string {
	return m.String() + ":" + symbol
}

// KlineCur 表示待写入 Redis 当前闭合 K 线缓存的一条记录。
type KlineCur struct {
	Market    string
	Symbol    string
	PeriodMin int
	Raw       []byte
}

// Pct 计算相对昨收涨跌幅（百分比，保留两位小数）。
func Pct(last, preClose float64) float64 {
	if preClose <= 0 {
		return 0
	}
	p := (last - preClose) / preClose * 100
	return float64(int(p*100+0.5*sign(p))) / 100
}

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}
