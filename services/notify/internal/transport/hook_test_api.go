package transport

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

// EndpointLookup 用户已启用 Webhook 端点查询接口（由 PGStore 实现）。
type EndpointLookup interface {
	WebhookEndpointsByUser(ctx context.Context, userID string) ([]*application.WebhookEndpointRow, error)
}

// RegisterHookTest 注册开发者 Webhook 连通性测试端点（POST /internal/v1/hooks/test）：
// 从 user_webhook_endpoint 读取首个已启用的 webhook 端点，经 SSRF 校验后发送带 v2 签名的 hook_ping 事件。
func RegisterHookTest(r *gin.Engine, store EndpointLookup, token string) {
	r.POST("/internal/v1/hooks/test", httpx.GinInternalAuth(token), httpx.MaxBodyMiddleware(maxInternalBodyBytes), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "user_id required")
			return
		}
		if store == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "endpoint store unavailable")
			return
		}
		eps, err := store.WebhookEndpointsByUser(c.Request.Context(), req.UserID)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query endpoints failed")
			return
		}
		var ep *application.WebhookEndpointRow
		for _, candidate := range eps {
			if candidate == nil {
				continue
			}
			epType := channel.NormalizeChannelName(candidate.EndpointType)
			if epType == "" || epType == "webhook" {
				ep = candidate
				break
			}
		}
		if ep == nil || ep.URL == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "webhook endpoint not configured")
			return
		}
		safeURL, err := secretx.ValidateBaseURL(ep.URL)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid webhook url: "+err.Error())
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"eventType": "hook_ping",
			"userId":    req.UserID,
			"ts":        time.Now().UnixMilli(),
			"message":   "hq-push-gate webhook connectivity test",
		})
		status, latencyMs, err := channel.SendWebhookProbe(
			c.Request.Context(),
			channel.WebhookTarget{URL: safeURL, AppSecret: ep.Secret},
			"hook_ping",
			payload,
		)
		if err != nil {
			c.JSON(http.StatusBadGateway, map[string]any{
				"code": 50312,
				"msg":  "webhook test failed: " + err.Error(),
				"data": map[string]any{
					"delivered":   false,
					"status_code": status,
					"latency_ms":  latencyMs,
				},
			})
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{
			"delivered":   true,
			"status_code": status,
			"latency_ms":  latencyMs,
		})
	})
}
