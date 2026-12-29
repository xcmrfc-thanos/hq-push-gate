// Package config 提供 hq-gateway 环境变量配置加载（前缀 HQ_GATEWAY_）。
package config

import (
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// DefaultInternalToken 本地开发默认内部令牌；生产环境（HQ_PROFILE=prod）由 GuardProd 禁止使用。
const DefaultInternalToken = "dev-internal-token"

// Config 定义 hq-gateway 服务运行时配置（前缀 HQ_GATEWAY_）。
type Config struct {
	HTTPAddr      string
	KafkaBrokers  []string
	MaxBatchTicks int

	// 内置行情源选择：off（默认，仅 HTTP 被动接入）/ sim（内置模拟源）/ eastmoney（东财快照源）；
	// 支持逗号分隔主备顺序（如 "eastmoney,sim"）或搭配 BackupSource 自动启用 FailoverSource 容灾。
	Source                 string
	BackupSource           string        // 可选备用行情源名称（如 sim）
	SourceStaleTimeout     time.Duration // 主备行情源流静默超时阈值（默认 30s）
	SourceRecoveryInterval time.Duration // 备源运行期间主源恢复探测周期（默认 30s）

	SimRate    float64 // sim：每秒批次
	SimBatch   int     // sim：每批 tick 数
	SimSymbols int     // sim：模拟标的数量

	EastInterval   time.Duration // eastmoney：轮询周期
	EastMinGap     time.Duration // eastmoney：相邻请求最小间隔（频控）
	EastBackoff    time.Duration // eastmoney：退避基值
	EastBackoffMax time.Duration // eastmoney：退避封顶
	EastMaxBatch   int           // eastmoney：单请求 secid 上限
	EastSymbols    []string      // eastmoney：标的列表
	EastSession    bool          // eastmoney：仅在 A 股交易时段轮询
	InternalToken  string        // /internal/bench/* 内部鉴权令牌
	IngestToken    string        // /ingest/ticks 鉴权令牌（未配置时复用 InternalToken）
	IngestRPS      int           // /ingest/ticks 每秒最大批次（轻量令牌桶）
}

// Load 从环境变量加载 hq-gateway 配置。
func Load() Config {
	e := configx.New("HQ_GATEWAY")
	internalToken := e.Str("INTERNAL_TOKEN", DefaultInternalToken)
	return Config{
		HTTPAddr:      e.Str("HTTP_ADDR", ":23021"),
		KafkaBrokers:  e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		MaxBatchTicks: e.Int("MAX_BATCH_TICKS", 5000),

		Source:                 e.Str("SOURCE", "off"),
		BackupSource:           e.Str("BACKUP_SOURCE", ""),
		SourceStaleTimeout:     e.Duration("SOURCE_STALE_TIMEOUT", 30*time.Second),
		SourceRecoveryInterval: e.Duration("SOURCE_RECOVERY_INTERVAL", 30*time.Second),

		SimRate:    e.Float64("SIM_RATE", 5),
		SimBatch:   e.Int("SIM_BATCH", 2),
		SimSymbols: e.Int("SIM_SYMBOLS", 8),

		EastInterval:   e.Duration("EAST_INTERVAL", 3*time.Second),
		EastMinGap:     e.Duration("EAST_MIN_GAP", 500*time.Millisecond),
		EastBackoff:    e.Duration("EAST_BACKOFF", time.Second),
		EastBackoffMax: e.Duration("EAST_BACKOFF_MAX", 5*time.Minute),
		EastMaxBatch:   e.Int("EAST_MAX_BATCH", 80),
		EastSymbols:    e.List("EAST_SYMBOLS", []string{"600000", "000001", "300750", "600519", "601318", "000858"}),
		EastSession:    e.Bool("EAST_SESSION", false),
		InternalToken:  internalToken,
		IngestToken:    e.Str("INGEST_TOKEN", internalToken),
		IngestRPS:      e.Int("INGEST_RPS", 200),
	}
}
