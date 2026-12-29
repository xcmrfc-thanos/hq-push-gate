// Package config 提供 market-worker 环境变量配置加载（前缀 MARKET_WORKER_）。
package config

import (
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// DefaultClickHouseDSN 本地开发默认 ClickHouse DSN；生产环境（HQ_PROFILE=prod）由 GuardProd 禁止使用。
const DefaultClickHouseDSN = "clickhouse://127.0.0.1:23005/default?username=hqpush&password=hqpush"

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
}

// Load 从环境变量加载 market-worker 配置。
func Load() Config {
	e := configx.New("MARKET_WORKER")
	mergeWindowMs := e.Int64("MERGE_WINDOW_MS", 200)
	commitIntervalMs := e.Int64("COMMIT_INTERVAL_MS", 1000)
	flushIntervalMs := e.Int64("FLUSH_INTERVAL_MS", 1000)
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
	}
}
