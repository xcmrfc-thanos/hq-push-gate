package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
)

const (
	// EventTypeRuleUpsert 规则新增或更新事件类型。
	EventTypeRuleUpsert = "RULE_UPSERT"
	// EventTypeRuleDelete 规则删除事件类型。
	EventTypeRuleDelete = "RULE_DELETE"
	// EventTypeUserDataDelete 用户注销跨服务数据清理事件类型。
	EventTypeUserDataDelete = "USER_DATA_DELETE"

	// OutboxMaxRetry 单条 outbox 事件的最大重试次数，达到上限后转入 FAILED 死信。
	OutboxMaxRetry = 8
)

// OutboxRow 表示 outbox_event 表中的单条待发布记录。
type OutboxRow struct {
	ID          string    // 事件主键 UUID
	AggregateID string    // 聚合根标识（同聚合按序发布）
	EventType   string    // 事件类型（RULE_UPSERT / RULE_DELETE / USER_DATA_DELETE）
	EventKey    string    // 幂等业务键
	Payload     string    // JSONB 文本载荷
	RetryCount  int       // 已重试次数
	LastError   string    // 最近一次失败原因
	UpdatedAt   time.Time // 认领后的乐观锁令牌，状态回写必须匹配
}

// OutboxFailureKind 描述事件发布失败后的处置分类。
type OutboxFailureKind int

const (
	// OutboxFailureRetry 可重试的常规依赖失败，递增 retry_count 并按指数退避重试。
	OutboxFailureRetry OutboxFailureKind = iota
	// OutboxFailureDead 达到最大重试上限的终态失败，直接标记 FAILED 死信。
	OutboxFailureDead
	// OutboxFailureBreakerOpen 下游熔断器开路，释放回 PENDING 并延迟调度且不消耗 retry_count。
	OutboxFailureBreakerOpen
)

// OutboxPoisonError 表示载荷不可恢复的格式或字段错误，需立即转入死信而不重试。
type OutboxPoisonError struct {
	Err error
}

// Error 返回底层载荷解码错误信息。
func (e *OutboxPoisonError) Error() string {
	if e == nil || e.Err == nil {
		return "poison payload"
	}
	return e.Err.Error()
}

// Unwrap 返回被包装的原始错误。
func (e *OutboxPoisonError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// ClassifyOutboxFailure 根据错误类型与当前重试次数判定失败处置策略。
func ClassifyOutboxFailure(err error, retryCount int) OutboxFailureKind {
	if errors.Is(err, resilience.ErrOpen) {
		return OutboxFailureBreakerOpen
	}
	if retryCount+1 >= OutboxMaxRetry {
		return OutboxFailureDead
	}
	return OutboxFailureRetry
}

// OutboxRetryBackoff 计算指数退避间隔（10s 起翻倍，320s 封顶）。
func OutboxRetryBackoff(retryCount int) time.Duration {
	if retryCount < 0 {
		retryCount = 0
	}
	return time.Duration(1<<min(retryCount, 5)) * 10 * time.Second
}

// BuildRuleMsg 将规则类 outbox 载荷解码为标准 RuleMsg protobuf 消息。
// UPSERT 与 DELETE 均严格要求有效 ruleId、market、symbol 与 ruleType。
func BuildRuleMsg(r *OutboxRow) (*hqv1.RuleMsg, error) {
	if r == nil {
		return nil, errors.New("nil outbox row")
	}
	var p struct {
		RuleID      string `json:"ruleId"`
		Version     int64  `json:"version"`
		Op          string `json:"op"`
		Market      string `json:"market"`
		Symbol      string `json:"symbol"`
		RuleType    string `json:"ruleType"`
		Condition   string `json:"condition"`
		CooldownSec int32  `json:"cooldownSec"`
	}
	if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.RuleID) == "" {
		return nil, errors.New("missing ruleId")
	}
	op := p.Op
	if op == "" {
		op = "UPSERT"
	}
	if op != "UPSERT" && op != "DELETE" {
		return nil, fmt.Errorf("unknown op: %s", op)
	}
	if strings.TrimSpace(p.Symbol) == "" {
		return nil, errors.New("missing symbol")
	}
	market, ok := hqv1.Market_value[p.Market]
	if !ok {
		return nil, fmt.Errorf("unknown market: %s", p.Market)
	}
	ruleType, ok := hqv1.RuleType_value[p.RuleType]
	if !ok {
		return nil, fmt.Errorf("unknown rule type: %s", p.RuleType)
	}
	return &hqv1.RuleMsg{
		RuleId:      p.RuleID,
		Version:     p.Version,
		Op:          op,
		Market:      hqv1.Market(market),
		Symbol:      p.Symbol,
		Type:        hqv1.RuleType(ruleType),
		Condition:   p.Condition,
		CooldownSec: p.CooldownSec,
	}, nil
}

// ExtractUserDataDeleteUserID 从 USER_DATA_DELETE 载荷中提取目标用户 ID。
func ExtractUserDataDeleteUserID(r *OutboxRow) (string, error) {
	if r == nil {
		return "", errors.New("nil outbox row")
	}
	var p struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return "", err
	}
	userID := strings.TrimSpace(p.UserID)
	if userID == "" {
		return "", errors.New("missing user_id")
	}
	return userID, nil
}
