package config

import (
	"os"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// DefaultPGDSN 本地开发默认 DSN；生产（HQ_PROFILE=prod）由 GuardProd 拦截禁止使用。
const DefaultPGDSN = "postgres://hqpush:hqpush@127.0.0.1:23001/hqpush?sslmode=disable"

// Config outbox-publisher 配置（前缀 OUTBOX_PUB_）。
type Config struct {
	HTTPAddr        string // 健康检查/指标监听地址（默认 :23025）
	KafkaBrokers    []string
	PGDSN           string
	PollInterval    time.Duration
	BatchSize       int
	Retention       time.Duration // PUBLISHED 事件保留期（数据生命周期，docs/04 §6）
	CleanupInterval time.Duration // 清理扫描周期
	CleanupBatch    int           // 单批删除上限
	NotifyURL       string        // notify 内部 API 地址（HQ_NOTIFY_URL，用于 USER_DATA_DELETE 清理）
	InternalToken   string        // notify 内部 API 令牌（HQ_INTERNAL_TOKEN）
}

func Load() Config {
	e := configx.New("OUTBOX_PUB")
	// 跨服务共享端点/令牌走 HQ_ 前缀（与 biz-service/notify 对齐），
	// 未配置时 USER_DATA_DELETE 会走失败重试直至死信，不能被静默丢弃。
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
