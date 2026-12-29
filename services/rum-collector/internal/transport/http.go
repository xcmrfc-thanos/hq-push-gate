// Package transport 提供 rum-collector HTTP 接入层（基于共享 httpx Gin 引擎）。
package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/rum-collector/internal/application"
	"github.com/hqpush/gate/services/rum-collector/internal/config"
	"github.com/hqpush/gate/services/rum-collector/internal/domain"
	"github.com/hqpush/gate/services/rum-collector/internal/infrastructure"
)

const defaultMaxBodyBytes int64 = 32 * 1024

type server struct {
	collector *application.Collector
	limiter   *infrastructure.IPRateLimiter
	wildcard  bool
	origins   map[string]struct{}
}

// NewRouter 构建 rum-collector Gin 路由引擎：/api/v1/rum、/healthz、/readyz、/metrics。
func NewRouter(cfg config.Config, m *obs.Metrics) *gin.Engine {
	s := &server{
		collector: application.NewCollector(m),
		limiter: infrastructure.NewIPRateLimiterWithOptions(
			cfg.RateLimitRPS, cfg.RateLimitBurst, cfg.RateLimitMaxEntries, cfg.RateLimitIdleTTL,
		),
		origins: make(map[string]struct{}, len(cfg.AllowedOrigins)),
	}
	for _, o := range cfg.AllowedOrigins {
		o = strings.TrimSpace(o)
		if o == "*" {
			s.wildcard = true
			continue
		}
		if o != "" {
			s.origins[strings.TrimRight(o, "/")] = struct{}{}
		}
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBodyBytes
	}
	r := httpx.NewGinEngine(m, nil)
	r.Any("/api/v1/rum",
		s.corsMiddleware(),
		s.rateLimitMiddleware(),
		httpx.MaxBodyMiddleware(maxBody),
		s.handleRum,
	)
	return r
}

func (s *server) corsMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := strings.TrimRight(strings.TrimSpace(c.GetHeader("Origin")), "/")
		if origin != "" {
			if !s.originAllowed(origin) {
				s.reject(c, http.StatusForbidden, "bad_origin", "origin not allowed")
				c.Abort()
				return
			}
			if s.wildcard {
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

func (s *server) rateLimitMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodPost && !s.limiter.Allow(c.ClientIP()) {
			s.reject(c, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded")
			c.Abort()
			return
		}
		c.Next()
	}
}

func (s *server) handleRum(c *gin.Context) {
	if c.Request.Method == http.MethodOptions {
		c.Status(http.StatusNoContent)
		return
	}
	if c.Request.Method != http.MethodPost {
		c.Header("Allow", "POST, OPTIONS")
		s.reject(c, http.StatusMethodNotAllowed, "bad_method", "method not allowed")
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.reject(c, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
			return
		}
		s.reject(c, http.StatusBadRequest, "read_error", "read body failed")
		return
	}
	if len(strings.TrimSpace(string(body))) == 0 {
		s.reject(c, http.StatusBadRequest, "bad_json", "empty body")
		return
	}
	var ev domain.Event
	if err := json.Unmarshal(body, &ev); err != nil {
		s.reject(c, http.StatusBadRequest, "bad_json", "invalid json")
		return
	}
	if err := s.collector.Record(&ev); err != nil {
		s.reject(c, http.StatusBadRequest, err.Error(), "invalid event")
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *server) originAllowed(origin string) bool {
	if s.wildcard {
		return true
	}
	_, ok := s.origins[origin]
	return ok
}

func (s *server) reject(c *gin.Context, status int, reason, msg string) {
	s.collector.RecordRejected(reason)
	httpx.GinErr(c, status, status*100, msg)
}
