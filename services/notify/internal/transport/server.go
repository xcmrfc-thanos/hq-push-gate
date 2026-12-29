// Package transport 提供 notify 入站传输层适配器：
// 内部 REST API（补拉/ACK/投递统计/渠道管理/雷达推送/用户数据）、服务商签名回调与 Kafka 消费循环
// （接口与安全规范见 docs/architecture/05-security-and-api.md）。
package transport

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

const (
	rfc3339Milli         = "2006-01-02T15:04:05.000Z07:00"
	maxInternalBodyBytes = 1 << 20 // 1 MiB 内部写入端点请求体上限
)

// Puller 告警补拉与客户端 ACK 用例接口。
type Puller interface {
	Pull(ctx context.Context, userID string, cursor int64, limit int) ([]*domain.AlertRecord, error)
	Ack(ctx context.Context, userID, deliveryID string) (bool, error)
}

// Stats 规则投递质量统计查询接口。
type Stats interface {
	DeliveryStats(ctx context.Context) ([]domain.RuleStat, error)
}

// NewInternalMux 基于 httpx.NewGinEngine 构建标准内部 API 引擎（自动挂载恢复、W3C 追踪、
// /healthz、带超时边界的 /readyz 与 /metrics），并注册补拉/ACK/统计端点。
func NewInternalMux(p Puller, stats Stats, token string, metrics *obs.Metrics, readyFn func(context.Context) error) *gin.Engine {
	r := httpx.NewGinEngine(metrics, readyFn)
	registerInternalAPI(r, p, stats, token)
	return r
}

func registerInternalAPI(r *gin.Engine, p Puller, stats Stats, token string) {
	internal := r.Group("/internal", httpx.GinInternalAuth(token))

	internal.GET("/alerts", func(c *gin.Context) {
		userID := c.Query("user_id")
		if userID == "" {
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

	internal.POST("/alerts/ack", httpx.MaxBodyMiddleware(maxInternalBodyBytes), func(c *gin.Context) {
		var req struct {
			DeliveryID string `json:"delivery_id"`
			UserID     string `json:"user_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.DeliveryID == "" || req.UserID == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40005, "delivery_id and user_id required")
			return
		}
		ok, err := p.Ack(c.Request.Context(), req.UserID, req.DeliveryID)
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

func readBody(c *gin.Context) ([]byte, error) {
	return io.ReadAll(io.LimitReader(c.Request.Body, maxInternalBodyBytes))
}
