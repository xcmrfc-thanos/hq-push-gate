// Package config 加载并暴露 notify 服务的环境变量运行配置（统一 NOTIFY_ 前缀）。
package config

import (
	"time"

	"github.com/hqpush/gate/packages/configx"
)

const (
	// DefaultPGDSN 本地开发默认 PostgreSQL DSN；生产环境由 GuardProd 拦截禁止使用。
	DefaultPGDSN = "postgres://hqpush:hqpush@127.0.0.1:23001/hqpush?sslmode=disable"
	// DefaultInternalToken 本地开发弱内部令牌常量；生产环境由 GuardProd 拦截空值与该默认值。
	DefaultInternalToken = "dev-internal-token"
)

// MailConfig 邮件通道配置（NOTIFY_MAIL_*，未配置时邮件通道降级不可用）。
type MailConfig struct {
	Host     string
	Port     int
	TLSMode  string // ssl(默认) | starttls | plain
	Username string
	Password string
	Sender   string
}

// SmsConfig 短信通道配置（NOTIFY_SMS_*，DB 密文配置优先，环境变量兜底）。
type SmsConfig struct {
	Provider        string // 仅支持 aliyun
	AccessKeyID     string
	AccessKeySecret string
	SignName        string
	TemplateCode    string
	Endpoint        string
}

// Config notify 服务完整运行配置（环境变量前缀 NOTIFY_）。
type Config struct {
	HTTPAddr       string
	KafkaBrokers   []string
	RedisAddr      string
	RedisPass      string
	PGDSN          string
	GroupID        string
	RetryGroupID   string
	MaxRetry       int
	ExpireInterval time.Duration // 超窗 EXPIRED 扫描周期
	InternalToken  string        // 内部 API 共享令牌（biz-service / ws-gateway 调用）
	HookSecret     string        // 服务商回调 HMAC 密钥（生产环境必须非空）

	Mail MailConfig // 邮件通道回退配置
	Sms  SmsConfig  // 短信通道回退配置

	MailDailyLimit     int64   // 全局邮件日额度（<=0 表示不限）
	SmsDailyLimit      int64   // 全局短信日额度（<=0 表示不限）
	SmsUserDailyLimit  int64   // 单用户短信日上限
	MailUserDailyLimit int64   // 单用户邮件日上限
	MajorPct           float64 // 重大振幅阈值（优先邮件模式下触发短信补发）

	SendLogRetention     time.Duration // notify_send_log 保留期
	AlertRecordRetention time.Duration // alert_record 终态记录保留期
	CleanupInterval      time.Duration // 清理扫描周期
	CleanupBatchLimit    int           // 单批删除上限

	DispatchWorkers   int // 渠道异步发送 worker 数
	DispatchQueueSize int // 渠道异步队列长度

	OutboxEnabled         bool          // 是否启用内置 outbox 轮询与清理（NOTIFY_OUTBOX_ENABLED，默认 true）
	OutboxPollInterval    time.Duration // outbox 轮询周期（NOTIFY_OUTBOX_POLL_INTERVAL）
	OutboxBatchSize       int           // 单次认领 outbox 事件上限（NOTIFY_OUTBOX_BATCH_SIZE）
	OutboxRetention       time.Duration // PUBLISHED 事件保留期（NOTIFY_OUTBOX_RETENTION）
	OutboxCleanupInterval time.Duration // 历史已发布事件清理周期（NOTIFY_OUTBOX_CLEANUP_INTERVAL）
	OutboxCleanupBatch    int           // 单批清理上限（NOTIFY_OUTBOX_CLEANUP_BATCH）
}

// Load 从环境变量加载 notify 运行配置，缺省值使用安全防滥用基线
// （参见 docs/ops/security/anti-abuse.md）。
func Load() Config {
	e := configx.New("NOTIFY")
	return Config{
		HTTPAddr:       e.Str("HTTP_ADDR", ":23023"),
		KafkaBrokers:   e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		RedisAddr:      e.Str("REDIS_ADDR", "127.0.0.1:23002"),
		RedisPass:      e.Str("REDIS_PASSWORD", ""),
		PGDSN:          e.Str("PG_DSN", DefaultPGDSN),
		GroupID:        e.Str("GROUP_ID", "notify"),
		RetryGroupID:   e.Str("RETRY_GROUP_ID", "notify-retry"),
		MaxRetry:       e.Int("MAX_RETRY", 5),
		ExpireInterval: e.Duration("EXPIRE_INTERVAL", 10*time.Minute),
		InternalToken:  e.Str("INTERNAL_TOKEN", DefaultInternalToken),
		HookSecret:     e.Str("HOOK_SECRET", ""),

		Mail: MailConfig{
			Host:     e.Str("MAIL_HOST", ""),
			Port:     e.Int("MAIL_PORT", 465),
			TLSMode:  e.Str("MAIL_TLS_MODE", ""),
			Username: e.Str("MAIL_USERNAME", ""),
			Password: e.Str("MAIL_PASSWORD", ""),
			Sender:   e.Str("MAIL_SENDER", ""),
		},

		Sms: SmsConfig{
			Provider:        e.Str("SMS_PROVIDER", ""),
			AccessKeyID:     e.Str("SMS_AK", ""),
			AccessKeySecret: e.Str("SMS_SK", ""),
			SignName:        e.Str("SMS_SIGN", ""),
			TemplateCode:    e.Str("SMS_TEMPLATE", ""),
			Endpoint:        e.Str("SMS_ENDPOINT", ""),
		},

		MailDailyLimit:     e.Int64("MAIL_DAILY_LIMIT", 5000),
		SmsDailyLimit:      e.Int64("SMS_DAILY_LIMIT", 500),
		SmsUserDailyLimit:  e.Int64("SMS_USER_DAILY_LIMIT", 20),
		MailUserDailyLimit: e.Int64("MAIL_USER_DAILY_LIMIT", 50),
		MajorPct:           e.Float64("MAJOR_PCT", 9.8),

		SendLogRetention:     e.Duration("SEND_LOG_RETENTION", 90*24*time.Hour),
		AlertRecordRetention: e.Duration("ALERT_RECORD_RETENTION", 72*time.Hour),
		CleanupInterval:      e.Duration("CLEANUP_INTERVAL", time.Hour),
		CleanupBatchLimit:    e.Int("CLEANUP_BATCH", 1000),

		DispatchWorkers:   e.Int("DISPATCH_WORKERS", 4),
		DispatchQueueSize: e.Int("DISPATCH_QUEUE_SIZE", 2048),

		OutboxEnabled:         e.Bool("OUTBOX_ENABLED", true),
		OutboxPollInterval:    e.Duration("OUTBOX_POLL_INTERVAL", 500*time.Millisecond),
		OutboxBatchSize:       e.Int("OUTBOX_BATCH_SIZE", 100),
		OutboxRetention:       e.Duration("OUTBOX_RETENTION", 7*24*time.Hour),
		OutboxCleanupInterval: e.Duration("OUTBOX_CLEANUP_INTERVAL", time.Hour),
		OutboxCleanupBatch:    e.Int("OUTBOX_CLEANUP_BATCH", 1000),
	}
}
