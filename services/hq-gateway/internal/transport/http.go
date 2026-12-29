// Package transport 提供 hq-gateway HTTP 接入层（基于共享 httpx Gin 引擎）。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

const defaultIngestRPS = 200

type tokenBucket struct {
	mu     sync.Mutex
	rate   float64
	tokens float64
	last   time.Time
	now    func() time.Time
}

func newTokenBucket(rps int) *tokenBucket {
	if rps <= 0 {
		rps = defaultIngestRPS
	}
	now := time.Now()
	return &tokenBucket{
		rate:   float64(rps),
		tokens: float64(rps),
		last:   now,
		now:    time.Now,
	}
}

func (b *tokenBucket) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens += elapsed * b.rate
		if b.tokens > b.rate {
			b.tokens = b.rate
		}
		b.last = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// NewRouter 构建 Gin 路由引擎：挂载健康检查、指标、W3C traceparent 追踪与 POST /ingest/ticks 批量接入端点。
func NewRouter(
	ingest *application.IngestService,
	maxBatch int,
	metrics *obs.Metrics,
	readyFn func(context.Context) error,
	ingestToken string,
	ingestRPS int,
) *gin.Engine {
	r := httpx.NewGinEngine(metrics, readyFn)
	limiter := newTokenBucket(ingestRPS)
	maxBodyBytes := int64(maxBatch) * 512

	r.POST("/ingest/ticks",
		httpx.GinInternalAuth(ingestToken),
		httpx.MaxBodyMiddleware(maxBodyBytes),
		func(c *gin.Context) {
			if !limiter.allow() {
				httpx.GinErr(c, http.StatusTooManyRequests, 42901, "rate limit exceeded")
				return
			}
			body, err := io.ReadAll(c.Request.Body)
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					httpx.GinErr(c, http.StatusRequestEntityTooLarge, 41301, "payload too large")
					return
				}
				httpx.GinErr(c, http.StatusBadRequest, 40001, "read body failed")
				return
			}
			var ticks []*domain.Tick
			if err := json.Unmarshal(body, &ticks); err != nil {
				httpx.GinErr(c, http.StatusBadRequest, 40001, "invalid json: "+err.Error())
				return
			}
			if len(ticks) == 0 {
				httpx.GinErr(c, http.StatusBadRequest, 40002, "empty batch")
				return
			}
			if len(ticks) > maxBatch {
				httpx.GinErr(c, http.StatusBadRequest, 40003, "batch too large")
				return
			}
			for _, tk := range ticks {
				if tk == nil {
					httpx.GinErr(c, http.StatusBadRequest, 40004, "nil tick")
					return
				}
			}
			rejected, err := ingest.Ingest(c.Request.Context(), ticks)
			if err != nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50301, "publish failed")
				return
			}
			httpx.GinOK(c, http.StatusOK, map[string]int64{
				"accepted": int64(len(ticks) - rejected),
				"rejected": int64(rejected),
			})
		},
	)
	return r
}
