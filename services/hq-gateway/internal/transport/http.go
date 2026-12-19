// Package transport HTTP 接入层（Gin）。
package transport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/application"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// NewRouter 构建 Gin 路由：POST /ingest/ticks 批量接入。
func NewRouter(ingest *application.IngestService, maxBatch int, metrics *obs.Metrics, ready func() bool) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(traceMiddleware())
	metrics.RegisterGin(r, func(context.Context) bool { return ready() })
	r.POST("/ingest/ticks", func(c *gin.Context) {
		body, err := io.ReadAll(io.LimitReader(c.Request.Body, int64(maxBatch)*512))
		if err != nil {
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
		rejected, err := ingest.Ingest(c.Request.Context(), ticks)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50301, "publish failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]int64{
			"accepted": int64(len(ticks) - rejected), "rejected": int64(rejected),
		})
	})
	return r
}

// traceMiddleware gin 版 trace_id 传播（X-Trace-Id / W3C traceparent 读取，响应头写回）。
func traceMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := obs.TraceIDFromHeaders(c.Request.Header)
		if id == "" {
			id = obs.NewTraceID()
		}
		obs.WriteHTTPTraceHeaders(c.Writer.Header(), id)
		c.Request = c.Request.WithContext(obs.WithTrace(c.Request.Context(), id))
		c.Next()
	}
}
