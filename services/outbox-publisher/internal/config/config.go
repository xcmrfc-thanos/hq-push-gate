// Package config 提供 outbox-publisher 服务的环境变量配置加载与默认值定义。
package config

import (
	"os"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

const (
	// DefaultPGDSN 本地开发默认 PostgreSQL DSN；生产环境由 GuardProd 禁止使用。
	DefaultPGDSN = "postgres://hqpush:hqpush@127.0.0.1:23001/hqpush?sslmode=disable"
	// DefaultInternalToken 本地开发弱内部令牌常量；生产环境由 GuardProd 拦截空值与该默认值。
	DefaultInternalToken = "dev-internal-token"
)

// Config outbox-publisher 运行配置（服务私有前缀 OUTBOX_PUB_，跨服务共享项使用 HQ_ 前缀）。
type Config struct {
	HTTPAddr        string        // 健康检查与指标监听地址（默认 :23025）
	KafkaBrokers    []string      // Kafka Broker 地址列表
	PGDSN           string        // PostgreSQL 连接串
	PollInterval    time.Duration // outbox 轮询周期
	BatchSize       int           // 单次认领事件上限
	Retention       time.Duration // PUBLISHED 事件保留期（见 docs/architecture/03-data-and-contracts.md）
	CleanupInterval time.Duration // 历史已发布事件清理周期
	CleanupBatch    int           // 单批清理上限
	NotifyURL       string        // notify 内部 API 基址（HQ_NOTIFY_URL）
	InternalToken   string        // 跨服务内部鉴权令牌（HQ_INTERNAL_TOKEN）
}

// Load 从环境变量加载 outbox-publisher 配置。
func Load() Config {
	e := configx.New("OUTBOX_PUB")
	// 跨服务共享端点与令牌走 HQ_ 前缀，未配置时 USER_DATA_DELETE 走重试与死信，不静默丢弃。
	notifyURL := strings.TrimSpace(os.Getenv("HQ_NOTIFY_URL"))
	internalToken := strings.TrimSpace(os.Getenv("HQ_INTERNAL_TOKEN"))
	return Config{
		HTTPAddr:        e.Str("HTTP_ADDR", ":23025"),
		KafkaBrokers:    e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		PGDSN:           e.Str("PG_DSN", DefaultPGDSN),
		PollInterval:    e.Duration("POLL_INTERVAL", 500*time.Millisecond),
		BatchSize:       e.Int("BATCH_SIZE", 100),
		Retention:       e.Duration("RETENTION", 7*24*time.Hour),
		CleanupInterval: e.Duration("CLEANUP_INTERVAL", time.Hour),
		CleanupBatch:    e.Int("CLEANUP_BATCH", 1000),
		NotifyURL:       notifyURL,
		InternalToken:   internalToken,
	}
}
