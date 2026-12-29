// Package application 编排 notify 核心用例：告警收件箱幂等入库与路由、补拉与 ACK、
// 基于装饰器管线的多渠道投递决策以及后台生命周期维护任务。
package application

import (
	"context"
	"strings"
	"time"
)

// SendLogWriter 外部渠道发送审计日志写入端口（PGStore 及单测替身均实现）。
type SendLogWriter interface {
	InsertSendLogs(ctx context.Context, logs []*SendLogRow) error
}

// ContactStore 可选合并查询用户邮箱与手机号接口，避免单次投递触发两次 PG 查询。
type ContactStore interface {
	ContactOfUser(ctx context.Context, userID string) (email, phone string, err error)
}

// DispatchStore 投递决策器所需的持久化查询与审计写入接口（由 PostgreSQL 仓储实现）。
type DispatchStore interface {
	VipByID(ctx context.Context, userID string) (*VipRow, error)
	EmailOfUser(ctx context.Context, userID string) (string, error)
	PhoneOfUser(ctx context.Context, userID string) (string, error)
	SendLogWriter
	DeveloperByUser(ctx context.Context, userID string) (*DeveloperRow, error)
	WebhookEndpointsByUser(ctx context.Context, userID string) ([]*WebhookEndpointRow, error)
}

// EndpointHealthStore 外部端点健康度持久化接口（基于 PostgreSQL 原子自增与自愈）。
type EndpointHealthStore interface {
	RecordEndpointSuccess(ctx context.Context, endpointID string) error
	RecordEndpointFailure(ctx context.Context, endpointID string, threshold int) (consecutive int, err error)
}

// DailyPushStore 可选的用户日推送量查询接口（当 Redis 不可用时作为每日推送上限的 PG 回退）。
type DailyPushStore interface {
	CountUserDailySent(ctx context.Context, userID string, since time.Time) (int64, error)
}

// WebhookEndpointRow 用户多端点 Webhook/IM 配置（对应 user_webhook_endpoint，secret 已由仓储层解密）。
type WebhookEndpointRow struct {
	ID                  string
	UserID              string
	Name                string
	EndpointType        string // webhook | feishu | dd | dingtalk | wecom
	URL                 string
	Secret              string
	TemplateBody        string
	TradingHoursOnly    bool
	QuietHoursJSON      string
	BatchWindowSec      int
	HealthStatus        string // healthy | degraded
	ConsecutiveFailures int
	LastErrorAt         time.Time
}

// DeveloperRow 开放平台开发者接入配置（对应 api_developer_config，仅保留 AK/SK 与推送模式）。
type DeveloperRow struct {
	AccessKey string
	PushMode  string // ws | webhook
	AppSecret string // 已解密的 HMAC 签名密钥
}

// VipRow 用户套餐与推送治理策略（对应 user_vip）。
type VipRow struct {
	PlanType       string
	AllowSMS       bool
	ChannelDefault string // sms | email | dd | dingtalk | feishu | webhook | wecom
	QuietHoursJSON string
	DailyPushLimit int // 每日总推送上限（<=0 表示不限）
}

// SendLogRow 外部渠道发送审计日志（对应 notify_send_log）。
type SendLogRow struct {
	UserID        string
	RuleID        string
	EventID       string
	Channel       string
	Provider      string
	Recipient     string
	ProviderMsgID string
	Status        string // SENT | FAIL
	Error         string
}

// DispatchConfig 投递决策器运行参数。
type DispatchConfig struct {
	MajorPct   float64       // 重大振幅阈值（百分比），优先邮件模式下触发短信补发
	JobTimeout time.Duration // 单个异步投递任务的执行超时上限（默认 15s）
}

// SanitizeSendLogRecipient 剥离收件地址中可能混入的 "|" 附加段，确保落库与导出零密钥泄露
// （规范见 docs/ops/security/compliance-privacy.md）。
func SanitizeSendLogRecipient(recipient string) string {
	if i := strings.IndexByte(recipient, '|'); i >= 0 {
		return strings.TrimSpace(recipient[:i])
	}
	return recipient
}
