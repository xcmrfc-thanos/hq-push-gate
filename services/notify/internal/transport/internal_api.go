// Package transport 内部 API：告警补拉、ACK、渠道配置管理（Gin 版）。
package transport

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

const rfc3339Milli = "2006-01-02T15:04:05.000Z07:00"

// Puller 补拉与 ACK 用例接口。
type Puller interface {
	Pull(ctx context.Context, userID, cursor int64, limit int) ([]*domain.AlertRecord, error)
	Ack(ctx context.Context, deliveryID string) (bool, error)
}

// Stats 投递统计用例接口（B28 条件质量报表）。
type Stats interface {
	DeliveryStats(ctx context.Context) ([]domain.RuleStat, error)
}

// NewInternalMux 构建 Gin 路由器（内部 API：alerts / ack / stats）。
func NewInternalMux(p Puller, stats Stats, token string) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(ginTraceMiddleware())
	registerInternalAPI(r, p, stats, token)
	return r
}

// ginAuth 返回恒时比较 X-Internal-Token 的中间件。
func ginAuth(token string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if token == "" || subtle.ConstantTimeCompare([]byte(c.GetHeader("X-Internal-Token")), []byte(token)) != 1 {
			httpx.GinErr(c, http.StatusUnauthorized, 40103, "unauthorized")
			c.Abort()
			return
		}
		c.Next()
	}
}

// ginTraceMiddleware gin 版 trace_id 传播（读取/生成 X-Trace-Id，写入 context 和响应头）。
func ginTraceMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(obs.TraceHeader)
		if id == "" {
			id = obs.NewTraceID()
		}
		c.Header(obs.TraceHeader, id)
		c.Request = c.Request.WithContext(obs.WithTrace(c.Request.Context(), id))
		c.Next()
	}
}

func registerInternalAPI(r *gin.Engine, p Puller, stats Stats, token string) {
	auth := ginAuth(token)
	internal := r.Group("/internal", auth)

	internal.GET("/alerts", func(c *gin.Context) {
		userID, err := strconv.ParseInt(c.Query("user_id"), 10, 64)
		if err != nil || userID <= 0 {
			httpx.GinErr(c, http.StatusBadRequest, 40004, "invalid user_id")
			return
		}
		cursor, _ := strconv.ParseInt(c.Query("cursor"), 10, 64)
		limit, _ := strconv.Atoi(c.Query("limit"))
		records, err := p.Pull(c.Request.Context(), userID, cursor, limit)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50302, "pull failed")
			return
		}
		var next int64
		if len(records) > 0 {
			next = records[len(records)-1].CursorID
		}
		data := make([]map[string]any, 0, len(records))
		for _, rec := range records {
			data = append(data, map[string]any{
				"delivery_id": rec.DeliveryID,
				"event_id":    rec.EventID,
				"rule_id":     rec.RuleID,
				"market":      rec.Market,
				"symbol":      rec.Symbol,
				"title":       rec.Title,
				"trigger_at":  rec.TriggerAt.Format(rfc3339Milli),
				"cursor_id":   rec.CursorID,
			})
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{"items": data, "next_cursor": next})
	})

	internal.POST("/alerts/ack", func(c *gin.Context) {
		var req struct {
			DeliveryID string `json:"delivery_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.DeliveryID == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40005, "delivery_id required")
			return
		}
		ok, err := p.Ack(c.Request.Context(), req.DeliveryID)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50303, "ack failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]bool{"updated": ok})
	})

	internal.GET("/v1/stats/delivery", func(c *gin.Context) {
		if stats == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50310, "stats unavailable")
			return
		}
		rows, err := stats.DeliveryStats(c.Request.Context())
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50302, "stats failed")
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{"rules": rows})
	})
}

// readBody 安全读取 request body（限 1 MiB）。
func readBody(c *gin.Context) ([]byte, error) {
	return io.ReadAll(io.LimitReader(c.Request.Body, 1<<20))
}
