package domain

import "time"

// 行情权益档位常量（见 docs/architecture/03-data-and-contracts.md 与 docs/architecture/07-adr.md）：
//   - free：quote 合并帧 10s；kline 仅支持 kline@1m；
//   - vip1~vip3：quote 合并帧 3s；kline 支持全周期（1m~1d）。
const (
	// PlanFree 免费档套餐标识。
	PlanFree = "free"

	// QuoteIntervalFree 免费档行情合并帧推送周期。
	QuoteIntervalFree = 10 * time.Second
	// QuoteIntervalVip 付费档行情合并帧推送周期。
	QuoteIntervalVip = 3 * time.Second

	// KlineFreeMaxPeriod 免费档允许订阅的最大 K 线周期（分钟）。
	KlineFreeMaxPeriod = int32(1)
)

// Entitlement 单条连接的行情权益快照（建连时读取，复核器周期更新）。
type Entitlement struct {
	PlanType      string
	QuoteInterval time.Duration
}

// NewEntitlement 按套餐构造权益（白名单 vip1~vip3；未知或空值按 free 兜底）。
func NewEntitlement(planType string) *Entitlement {
	switch planType {
	case "vip1", "vip2", "vip3":
		return &Entitlement{PlanType: planType, QuoteInterval: QuoteIntervalVip}
	default:
		return &Entitlement{PlanType: PlanFree, QuoteInterval: QuoteIntervalFree}
	}
}

// IsVip 判断当前权益是否为付费档（vip1~vip3）。
func (e *Entitlement) IsVip() bool { return e.PlanType != PlanFree }

// KlineAllowed 判断当前档位是否允许订阅指定分钟周期的 K 线。
func (e *Entitlement) KlineAllowed(periodMin int32) bool {
	if e.IsVip() {
		return true
	}
	return periodMin <= KlineFreeMaxPeriod
}
