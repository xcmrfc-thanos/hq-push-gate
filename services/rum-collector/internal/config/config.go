// Package config 提供 rum-collector 环境变量配置加载（前缀 RUM_）。
package config

import (
	"os"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// Config 定义 rum-collector 服务运行时配置（前缀 RUM_）。
type Config struct {
	HTTPAddr            string        // 健康检查、指标与 RUM 上报监听地址（默认 :23043）
	AllowedOrigins      []string      // 允许的浏览器 Origin；prod 环境拒绝通配符 "*"，未配置时默认 fail-closed
	MaxBodyBytes        int64         // 单次上报请求体上限（默认 32KB）
	RateLimitRPS        float64       // 单 IP 每秒允许上报速率（默认 30）
	RateLimitBurst      int           // 单 IP 突发容量（默认 60）
	RateLimitMaxEntries int           // 限流表最大追踪 IP 数（默认 10000，防伪造 IP 洪泛 OOM）
	RateLimitIdleTTL    time.Duration // 限流条目空闲过期时间（默认 5m）
}

// Load 从环境变量加载配置；当 HQ_PROFILE=prod 时拒绝 "*" 默认值并剔除通配符配置（fail-closed）。
func Load() Config {
	e := configx.New("RUM")
	isProd := os.Getenv("HQ_PROFILE") == "prod"
	origins := e.List("ALLOWED_ORIGINS", nil)
	if isProd {
		filtered := make([]string, 0, len(origins))
		for _, o := range origins {
			o = strings.TrimSpace(o)
			if o == "" || o == "*" {
				continue
			}
			filtered = append(filtered, o)
		}
		origins = filtered
	} else if len(origins) == 0 {
		origins = []string{"*"}
	}
	return Config{
		HTTPAddr:            e.Str("HTTP_ADDR", ":23043"),
		AllowedOrigins:      origins,
		MaxBodyBytes:        e.Int64("MAX_BODY_BYTES", 32*1024),
		RateLimitRPS:        e.Float64("RATE_LIMIT_RPS", 30),
		RateLimitBurst:      e.Int("RATE_LIMIT_BURST", 60),
		RateLimitMaxEntries: e.Int("RATE_LIMIT_MAX_ENTRIES", 10000),
		RateLimitIdleTTL:    e.Duration("RATE_LIMIT_IDLE_TTL", 5*time.Minute),
	}
}
