// Package domain 定义 notify 核心领域模型：告警投递状态机、静默时段值对象与统一 12 变量模板渲染器。
// 本包零基础设施依赖，不依赖 Kafka、Redis、PostgreSQL 或 Web 框架。
package domain

import "time"

// 告警投递状态机常量：PENDING -> SENT -> ACKED；超窗未 ACK -> EXPIRED
// （契约见 docs/architecture/03-data-and-contracts.md）。
const (
	StatusPending = "PENDING"
	StatusSent    = "SENT"
	StatusAcked   = "ACKED"
	StatusExpired = "EXPIRED"
)

// CanTransition 判断投递状态迁移是否合法（ACKED 与 EXPIRED 为终态，不可回退）。
func CanTransition(from, to string) bool {
	switch from {
	case StatusPending:
		return to == StatusSent || to == StatusAcked || to == StatusExpired
	case StatusSent:
		return to == StatusAcked || to == StatusExpired
	default:
		return false
	}
}

// AlertRecord 告警收件箱持久化领域模型（对应 alert_record 表）。
type AlertRecord struct {
	DeliveryID string
	EventID    string
	RuleID     string
	UserID     string
	Market     string
	Symbol     string
	Title      string
	TriggerAt  time.Time
	Status     string
	CursorID   int64
}

// Pullable 判断告警记录是否在补拉窗口内且尚未进入终态。
func Pullable(r *AlertRecord, now time.Time, window time.Duration) bool {
	if r == nil {
		return false
	}
	if r.Status != StatusPending && r.Status != StatusSent {
		return false
	}
	return now.Sub(r.TriggerAt) < window
}

// RuleStat 单规则投递聚合统计模型（供条件质量报表查询）。
type RuleStat struct {
	RuleID  string `json:"rule_id"`
	Market  string `json:"market"`
	Symbol  string `json:"symbol"`
	Pending int    `json:"pending"`
	Sent    int    `json:"sent"`
	Acked   int    `json:"acked"`
	Expired int    `json:"expired"`
}
