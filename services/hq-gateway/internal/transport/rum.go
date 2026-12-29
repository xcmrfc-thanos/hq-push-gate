package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure"
)

const defaultRumMaxBodyBytes int64 = 32 * 1024

type rumHandler struct {
	collector *application.RumCollector
	limiter   *infrastructure.IPRateLimiter
	wildcard  bool
	origins   map[string]struct{}
}

// RegisterRum 在 Gin 路由引擎上挂载 /api/v1/rum 端点（含 CORS 校验、两段式 SLRU+TTL 按 IP 限流与请求体上限）。
func RegisterRum(r *gin.Engine, cfg config.RumConfig, m *obs.Metrics) {
	if len(cfg.TrustedProxies) > 0 {
		_ = r.SetTrustedProxies(cfg.TrustedProxies)
	}
	h := &rumHandler{
		collector: application.NewRumCollector(m),
		limiter: infrastructure.NewIPRateLimiterWithOptions(
			cfg.RateLimitRPS, cfg.RateLimitBurst, cfg.RateLimitMaxEntries, cfg.RateLimitIdleTTL,
		),
		origins: make(map[string]struct{}, len(cfg.AllowedOrigins)),
	}
	for _, o := range cfg.AllowedOrigins {
		o = strings.TrimSpace(o)
		if o == "*" {
			h.wildcard = true
			continue
		}
		if o != "" {
			h.origins[strings.TrimRight(o, "/")] = struct{}{}
		}
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultRumMaxBodyBytes
	}
	r.Any("/api/v1/rum",
		h.corsMiddleware(),
		h.rateLimitMiddleware(),
		httpx.MaxBodyMiddleware(maxBody),
		h.handleRum,
	)
}

func (h *rumHandler) corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := strings.TrimRight(strings.TrimSpace(c.GetHeader("Origin")), "/")
		if origin != "" {
			if !h.originAllowed(origin) {
				h.reject(c, http.StatusForbidden, "bad_origin", "origin not allowed")
				c.Abort()
				return
			}
			if h.wildcard {
				c.Header("Access-Control-Allow-Origin", "*")
			} else {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Add("Vary", "Origin")
			}
			c.Header("Access-Control-Allow-Methods", "POST, OPTIONS")
			c.Header("Access-Control-Allow-Headers", "Content-Type")
			c.Header("Access-Control-Max-Age", "600")
		}
		c.Next()
	}
}

func (h *rumHandler) rateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && !h.limiter.Allow(c.ClientIP()) {
			h.reject(c, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (h *rumHandler) handleRum(c *gin.Context) {
	if c.Request.Method == http.MethodOptions {
		c.Status(http.StatusNoContent)
		return
	}
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST, OPTIONS")
		h.reject(c, http.StatusMethodNotAllowed, "bad_method", "method not allowed")
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			h.reject(c, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
			return
		}
		h.reject(c, http.StatusBadRequest, "read_error", "read body failed")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		h.reject(c, http.StatusBadRequest, "bad_json", "empty body")
		return
	}
	var ev domain.RumEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		h.reject(c, http.StatusBadRequest, "bad_json", "invalid json")
		return
	}
	if err := h.collector.Record(&ev); err != nil {
		h.reject(c, http.StatusBadRequest, err.Error(), "invalid event")
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *rumHandler) originAllowed(origin string) bool {
	if h.wildcard {
		return true
	}
	_, ok := h.origins[origin]
	return ok
}

func (h *rumHandler) reject(c *gin.Context, status int, reason, msg string) {
	h.collector.RecordRejected(reason)
	httpx.GinErr(c, status, status*100, msg)
}
