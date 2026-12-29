// Package config 提供 ingest-worker 环境变量配置加载（前缀 INGEST_）。
package config

import "github.com/hqpush/gate/packages/configx"

// DefaultClickHouseDSN 本地开发默认 DSN；生产环境（HQ_PROFILE=prod）由 GuardProd 禁止使用。
const DefaultClickHouseDSN = "clickhouse://127.0.0.1:23005/default?username=hqpush&password=hqpush"

// Config 定义 ingest-worker 服务运行时配置（前缀 INGEST_）。
type Config struct {
	HTTPAddr      string // 健康检查与 Prometheus 指标监听端口（默认 :23027）
	KafkaBrokers  []string
	GroupID       string
	ClickHouseDSN string // 为空时跳过 ClickHouse 写入（仅推进 offset）
	DorisDSN      string // 为空时关闭 alert_event Doris 归档
	BatchSize     int
	FlushInterval int64 // 定时刷写周期（毫秒）
}

// Load 从环境变量加载 ingest-worker 配置。
func Load() Config {
	e := configx.New("INGEST")
	return Config{
		HTTPAddr:      e.Str("HTTP_ADDR", ":23027"),
		KafkaBrokers:  e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		GroupID:       e.Str("GROUP_ID", "ingest-worker"),
		ClickHouseDSN: e.Str("CLICKHOUSE_DSN", DefaultClickHouseDSN),
		DorisDSN:      e.Str("DORIS_DSN", ""),
		BatchSize:     e.Int("BATCH_SIZE", 5000),
		FlushInterval: e.Int64("FLUSH_INTERVAL_MS", 1000),
	}
}
