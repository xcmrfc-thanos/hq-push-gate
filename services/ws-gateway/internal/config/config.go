// Package config 提供 ws-gateway 环境变量配置加载（前缀 WS_GATEWAY_）。
package config

import (
	"os"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/configx"
)

// Config ws-gateway 运行配置（前缀 WS_GATEWAY_）。
type Config struct {
	HTTPAddr      string
	KafkaBrokers  []string
	RedisAddr     string
	RedisPass     string
	GatewayID     string
	Slots         []uint32 // 本实例可竞争的 ws_push 槽位候选（默认 0..63）
	MaxSlots      int      // 单实例最多持有的槽位数（默认 4；HPA 16 副本 × 4 = 64 槽）
	JWTSecret     string
	NotifyURL     string // notify 内部 API（ACK 回调）
	InternalToken string
	// BizEntitlementURL 与 HQInternalToken 为可选 VIP 缓存未命中回源配置（BIZ_ENTITLEMENT_URL + HQ_INTERNAL_TOKEN）；
	// 两者均配置时才启用 GET /internal/v1/entitlement/{uid} 回源，否则保持既有降级行为。
	BizEntitlementURL string
	HQInternalToken   string
	// AllowedOrigins Origin 白名单（WS_GATEWAY_ALLOWED_ORIGINS，逗号分隔；空表示默认同源检查）。
	AllowedOrigins []string

	LeaseTTL        time.Duration // 槽位租约 TTL
	LeaseRenew      time.Duration // 租约续期周期
	MaxSubs         int           // 单连接订阅上限（冻结契约：200）
	FrameRate       int           // 单连接帧速率上限（冻结契约：20/s）
	MaxConns        int           // 单实例最大在线连接数（0 表示不限；默认 200000）
	MaxConnsPerUser int           // 单用户最大在线连接数（0 表示不限；默认 10）
	PingInterval    time.Duration // 服务端主动 ping 周期（默认 30s；<=0 关闭）
	ReadTimeout     time.Duration // 连接读超时（pong 续期；默认 90s）
	DrainGrace      time.Duration // 摘流优雅退出等待时长
	EntitleRecheck  time.Duration // 在线连接套餐权益复核周期（见 docs/architecture/07-adr.md）
}

func allSlots() []uint32 {
	out := make([]uint32, 0, 64)
	for i := uint32(0); i < 64; i++ {
		out = append(out, i)
	}
	return out
}

// Load 从环境变量加载 ws-gateway 配置并填充默认值。
func Load() Config {
	e := configx.New("WS_GATEWAY")
	gwID := e.Str("GATEWAY_ID", "")
	if gwID == "" {
		h, _ := os.Hostname()
		gwID = "ws-" + strings.ToLower(h)
	}
	return Config{
		HTTPAddr:          e.Str("HTTP_ADDR", ":23024"),
		KafkaBrokers:      e.List("KAFKA_BROKERS", []string{"127.0.0.1:23003"}),
		RedisAddr:         e.Str("REDIS_ADDR", "127.0.0.1:23002"),
		RedisPass:         e.Str("REDIS_PASSWORD", ""),
		GatewayID:         gwID,
		Slots:             e.Uint32List("SLOTS", allSlots()),
		MaxSlots:          e.Int("MAX_SLOTS", 4),
		JWTSecret:         e.Str("JWT_SECRET", "dev-jwt-secret"),
		NotifyURL:         e.Str("NOTIFY_URL", "http://127.0.0.1:23023"),
		InternalToken:     e.Str("INTERNAL_TOKEN", "dev-internal-token"),
		BizEntitlementURL: strings.TrimSpace(os.Getenv("BIZ_ENTITLEMENT_URL")),
		HQInternalToken:   strings.TrimSpace(os.Getenv("HQ_INTERNAL_TOKEN")),
		AllowedOrigins:    splitCSV(e.Str("ALLOWED_ORIGINS", "")),
		LeaseTTL:          e.Duration("LEASE_TTL", 15*time.Second),
		LeaseRenew:        e.Duration("LEASE_RENEW", 5*time.Second),
		MaxSubs:           e.Int("MAX_SUBS", 200),
		FrameRate:         e.Int("FRAME_RATE", 20),
		MaxConns:          e.Int("MAX_CONNS", 200000),
		MaxConnsPerUser:   e.Int("MAX_CONNS_PER_USER", 10),
		PingInterval:      e.Duration("PING_INTERVAL", 30*time.Second),
		ReadTimeout:       e.Duration("READ_TIMEOUT", 90*time.Second),
		DrainGrace:        e.Duration("DRAIN_GRACE", 10*time.Second),
		EntitleRecheck:    e.Duration("ENTITLE_RECHECK", 5*time.Minute),
	}
}

func splitCSV(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
