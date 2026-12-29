// Package config 提供 market-worker 环境变量配置加载（前缀 MARKET_WORKER_）。
package config

import (
	"fmt"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// DefaultClickHouseDSN 本地开发默认 ClickHouse DSN；生产环境（HQ_PROFILE=prod）由 GuardProd 禁止使用。
const DefaultClickHouseDSN = "clickhouse://127.0.0.1:23005/default?username=hqpush&password=hqpush"

// 实时计算引擎模式常量（MARKET_WORKER_COMPUTE_MODE）。
const (
	ComputeModeFlink = "flink"
	ComputeModeGo    = "go"
)

// Config 定义 market-worker 合并服务运行时配置（前缀 MARKET_WORKER_）。
type Config struct {
	HTTPAddr      string
	KafkaBrokers  []string
	RedisAddr     string
	RedisPass     string
	ClickHouseDSN string

	EnablePush         bool
	EnableIngest       bool
	EnableAlertArchive bool

	GroupID        string
	MergeWindow    time.Duration // 行情合并窗口（丢旧保新，MARKET_WORKER_MERGE_WINDOW_MS）
	CommitInterval time.Duration // tick offset 批量提交周期（MARKET_WORKER_COMMIT_INTERVAL_MS）
	BatchSize      int           // ClickHouse 落库批量上限（MARKET_WORKER_BATCH_SIZE）
	FlushInterval  time.Duration // ClickHouse 定时刷写周期（MARKET_WORKER_FLUSH_INTERVAL_MS）

	ComputeMode   string // 实时计算模式：flink（默认）或 go（MARKET_WORKER_COMPUTE_MODE）
	PGDSN         string // 规则冷启动水合 PostgreSQL DSN（可选，MARKET_WORKER_PG_DSN）
	EngineGroupID string // Go 轻量计算引擎 Kafka 消费组前缀（MARKET_WORKER_ENGINE_GROUP_ID）
	KlineGraceMS  int64  // 1m K 线乱序宽限窗口毫秒数（MARKET_WORKER_KLINE_GRACE_MS）
}

// ParseComputeMode 解析并校验 MARKET_WORKER_COMPUTE_MODE（空值回落默认 flink）。
func ParseComputeMode(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return ComputeModeFlink, nil
	}
	switch v {
	case ComputeModeFlink, ComputeModeGo:
		return v, nil
	default:
		return "", fmt.Errorf("invalid MARKET_WORKER_COMPUTE_MODE %q: must be %q or %q", raw, ComputeModeGo, ComputeModeFlink)
	}
}

// Load 从环境变量加载 market-worker 配置并校验非法配置值。
func Load() (Config, error) {
	e := configx.New("MARKET_WORKER")
	mergeWindowMs := e.Int64("MERGE_WINDOW_MS", 200)
	commitIntervalMs := e.Int64("COMMIT_INTERVAL_MS", 1000)
	flushIntervalMs := e.Int64("FLUSH_INTERVAL_MS", 1000)

	computeMode, err := ParseComputeMode(e.Str("COMPUTE_MODE", ComputeModeFlink))
	if err != nil {
		return Config{}, err
	}
	klineGraceMS := e.Int64("KLINE_GRACE_MS", 2000)
	if klineGraceMS < 0 {
		return Config{}, fmt.Errorf("invalid MARKET_WORKER_KLINE_GRACE_MS %d: must be >= 0", klineGraceMS)
	}

	return Config{
		HTTPAddr:           e.Str("HTTP_ADDR", ":23022"),
		KafkaBrokers:       e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		RedisAddr:          e.Str("REDIS_ADDR", "127.0.0.1:23002"),
		RedisPass:          e.Str("REDIS_PASSWORD", ""),
		ClickHouseDSN:      e.Str("CLICKHOUSE_DSN", DefaultClickHouseDSN),
		EnablePush:         e.Bool("ENABLE_PUSH", true),
		EnableIngest:       e.Bool("ENABLE_INGEST", true),
		EnableAlertArchive: e.Bool("ENABLE_ALERT_ARCHIVE", false),
		GroupID:            e.Str("GROUP_ID", "market-worker"),
		MergeWindow:        time.Duration(mergeWindowMs) * time.Millisecond,
		CommitInterval:     time.Duration(commitIntervalMs) * time.Millisecond,
		BatchSize:          e.Int("BATCH_SIZE", 5000),
		FlushInterval:      time.Duration(flushIntervalMs) * time.Millisecond,
		ComputeMode:        computeMode,
		PGDSN:              strings.TrimSpace(e.Str("PG_DSN", "")),
		EngineGroupID:      e.Str("ENGINE_GROUP_ID", "market-worker-engine"),
		KlineGraceMS:       klineGraceMS,
	}, nil
}
