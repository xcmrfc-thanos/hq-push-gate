// Package config 提供 quote-push 环境变量配置加载（前缀 QUOTE_PUSH_）。
package config

import (
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// Config 定义 quote-push 服务运行时配置（前缀 QUOTE_PUSH_）。
type Config struct {
	HTTPAddr       string
	KafkaBrokers   []string
	RedisAddr      string
	RedisPass      string
	GroupID        string
	MergeWindow    time.Duration // 行情合并窗口（丢旧保新）
	CommitInterval time.Duration // tick offset 批量提交周期（崩溃回放至多一个提交窗口）
}

// Load 从环境变量加载 quote-push 配置。
func Load() Config {
	e := configx.New("QUOTE_PUSH")
	return Config{
		HTTPAddr:       e.Str("HTTP_ADDR", ":23022"),
		KafkaBrokers:   e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		RedisAddr:      e.Str("REDIS_ADDR", "127.0.0.1:23002"),
		RedisPass:      e.Str("REDIS_PASSWORD", ""),
		GroupID:        e.Str("GROUP_ID", "quote-push"),
		MergeWindow:    e.Duration("MERGE_WINDOW", 200*time.Millisecond),
		CommitInterval: e.Duration("COMMIT_INTERVAL", time.Second),
	}
}
