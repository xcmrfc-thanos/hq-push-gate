// Package config 提供 hq-gateway 环境变量配置加载（前缀 HQ_GATEWAY_ 与 RUM_）。
package config

import (
	"os"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// DefaultInternalToken 本地开发默认内部令牌；生产环境（HQ_PROFILE=prod）由 GuardProd 禁止使用。
const DefaultInternalToken = "dev-internal-token"

// RumConfig 定义内置前端 RUM 采集端点运行时配置（前缀 RUM_）。
type RumConfig struct {
	AllowedOrigins      []string      // 允许的浏览器 Origin；prod 环境拒绝通配符 "*"，未配置时默认 fail-closed
	MaxBodyBytes        int64         // 单次上报请求体上限（默认 32KB）
	RateLimitRPS        float64       // 单 IP 每秒允许上报速率（默认 30）
	RateLimitBurst      int           // 单 IP 突发容量（默认 60）
	RateLimitMaxEntries int           // 限流表最大追踪 IP 数（默认 10000，防伪造 IP 洪泛 OOM）
	RateLimitIdleTTL    time.Duration // 限流条目空闲过期时间（默认 5m）
	TrustedProxies      []string      // 可信反向代理 CIDR 列表（RUM_TRUSTED_PROXIES）
}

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

	Rum RumConfig // 内置前端 RUM 上报端点配置（前缀 RUM_）
}

// LoadRum 从环境变量加载前端 RUM 配置（前缀 RUM_）；
// 当 HQ_PROFILE=prod 时拒绝 "*" 默认值并剔除通配符配置（fail-closed）。
func LoadRum() RumConfig {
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
	rps := e.Float64("RATE_LIMIT_RPS", 0)
	if rps <= 0 {
		if perMin := e.Float64("RATE_PER_MIN", 0); perMin > 0 {
			winSec := e.Float64("WINDOW_SEC", 60)
			if winSec <= 0 {
				winSec = 60
			}
			rps = perMin / winSec
		} else {
			rps = 30
		}
	}
	return RumConfig{
		AllowedOrigins:      origins,
		MaxBodyBytes:        e.Int64("MAX_BODY_BYTES", 32*1024),
		RateLimitRPS:        rps,
		RateLimitBurst:      e.Int("RATE_LIMIT_BURST", 60),
		RateLimitMaxEntries: e.Int("RATE_LIMIT_MAX_ENTRIES", 10000),
		RateLimitIdleTTL:    e.Duration("RATE_LIMIT_IDLE_TTL", 5*time.Minute),
		TrustedProxies:      e.List("TRUSTED_PROXIES", nil),
	}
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

		Rum: LoadRum(),
	}
}
