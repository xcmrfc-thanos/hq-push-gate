// Package transport 内部 API：告警补拉、ACK、渠道配置管理（Gin 版）。
package transport

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/channel"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

const rfc3339Milli = "2006-01-02T15:04:05.000Z07:00"

// Puller 补拉与 ACK 用例接口。
type Puller interface {
	Pull(ctx context.Context, userID string, cursor int64, limit int) ([]*domain.AlertRecord, error)
	Ack(ctx context.Context, deliveryID string) (bool, error)
}

// Stats 投递统计用例接口（B28 条件质量报表）。
type Stats interface {
	DeliveryStats(ctx context.Context) ([]domain.RuleStat, error)
}

// DeveloperLookup 开发者 webhook 配置读取接口（docs/14 P1-4 Hook Test Ping）。
type DeveloperLookup interface {
	DeveloperByUser(ctx context.Context, userID string) (*application.DeveloperRow, error)
}

// RadarStore 策略雷达 Hook 推送所需的用户信息读取接口（docs/14 P2-3）。
type RadarStore interface {
	DeveloperLookup
	VipByID(ctx context.Context, userID string) (*application.VipRow, error)
	EmailOfUser(ctx context.Context, userID string) (string, error)
}

// RadarSymbolItem 策略雷达入池/离池标的快照。
type RadarSymbolItem struct {
	Symbol    string  `json:"symbol"`
	Name      string  `json:"name,omitempty"`
	Last      float64 `json:"last"`
	Pct       float64 `json:"pct"`
	Amount    float64 `json:"amount,omitempty"`
	HitReason string  `json:"hit_reason,omitempty"`
}

// RegisterRadarHook 注册策略雷达动态池推送端点（POST /internal/v1/hooks/radar）
// 与自定义多端点连通性测试端点（POST /internal/v1/hooks/endpoint-test，docs/14 P2-3 / P3-1 / P3-2）。
// 支持 webhook（HMAC v2 签名 JSON）/ feishu / dd / wecom / email，以及显式端点 + 自定义模板渲染。
func RegisterRadarHook(r *gin.Engine, store RadarStore, mailSender channel.Sender, token string) {
	ddSender := channel.NewIMSender("dd")
	fsSender := channel.NewIMSender("feishu")
	wecomSender := channel.NewIMSender("wecom")

	sendExplicit := func(ctx context.Context, userID, radarID string, radarName, epType, targetURL, targetSecret,
		templateBody, eventType, market string, items []RadarSymbolItem, triggerTs int64) (int, int64, error) {
		safeURL, err := secretx.ValidateBaseURL(targetURL)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid url: %w", err)
		}
		vars := buildRadarTemplateVars(radarName, eventType, market, items, triggerTs)
		renderedText := formatRadarSummaryText(radarName, eventType, market, items, triggerTs)
		if strings.TrimSpace(templateBody) != "" {
			renderedText = channel.RenderTemplate(templateBody, vars)
		}

		switch strings.ToLower(strings.TrimSpace(epType)) {
		case "webhook":
			var body []byte
			if strings.TrimSpace(templateBody) != "" && json.Valid([]byte(renderedText)) {
				body = []byte(renderedText)
			} else {
				body, _ = json.Marshal(map[string]any{
					"eventType": eventType,
					"radarId":   radarID,
					"radarName": radarName,
					"userId":    userID,
					"market":    market,
					"count":     len(items),
					"symbols":   items,
					"summary":   renderedText,
					"triggerTs": triggerTs,
				})
			}
			return channel.SendWebhookProbe(
				ctx, channel.WebhookTarget{URL: safeURL, AppSecret: targetSecret}, eventType, body,
			)
		case "feishu", "dd", "wecom":
			bind := safeURL
			if targetSecret != "" {
				bind = safeURL + "|" + targetSecret
			}
			var sender channel.Sender = fsSender
			if epType == "dd" {
				sender = ddSender
			} else if epType == "wecom" {
				sender = wecomSender
			}
			start := time.Now()
			_, sendErr := sender.Send(ctx, channel.OutboundMessage{
				UserID:    userID,
				EventID:   fmt.Sprintf("radar:%s:%d", radarID, triggerTs),
				RuleID:    radarID,
				Recipient: bind,
				Body:      renderedText,
			})
			latency := time.Since(start).Milliseconds()
			if sendErr != nil {
				return 0, latency, sendErr
			}
			return http.StatusOK, latency, nil
		default:
			return 0, 0, fmt.Errorf("unsupported endpoint_type: %s", epType)
		}
	}

	r.POST("/internal/v1/hooks/endpoint-test", ginAuth(token), func(c *gin.Context) {
		var req struct {
			UserID       string `json:"user_id"`
			Name         string `json:"name"`
			EndpointType string `json:"endpoint_type"`
			TargetURL    string `json:"target_url"`
			TargetSecret string `json:"target_secret"`
			TemplateBody string `json:"template_body"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.TargetURL == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "target_url required")
			return
		}
		if _, err := secretx.ValidateBaseURL(req.TargetURL); err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid target_url: "+err.Error())
			return
		}
		epType := strings.ToLower(strings.TrimSpace(req.EndpointType))
		if epType == "" {
			epType = "webhook"
		}
		sample := []RadarSymbolItem{{
			Symbol: "600519", Name: "贵州茅台", Last: 1500.0, Pct: 3.2, Amount: 1.8e9, HitReason: "连通性测试样本",
		}}
		status, latencyMs, err := sendExplicit(
			c.Request.Context(), req.UserID, "", req.Name, epType, req.TargetURL, req.TargetSecret,
			req.TemplateBody, "hook_ping", "A_SHARE", sample, time.Now().UnixMilli(),
		)
		if err != nil {
			c.JSON(http.StatusBadGateway, map[string]any{
				"code": 50312,
				"msg":  "endpoint test failed: " + err.Error(),
				"data": map[string]any{"delivered": false, "status_code": status, "latency_ms": latencyMs, "error": err.Error()},
			})
			return
		}
		httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": status, "latency_ms": latencyMs})
	})

	r.POST("/internal/v1/hooks/radar", ginAuth(token), func(c *gin.Context) {
		var req struct {
			UserID       string            `json:"user_id"`
			RadarID      string            `json:"radar_id"`
			RadarName    string            `json:"radar_name"`
			Channel      string            `json:"channel"`
			EventType    string            `json:"event_type"`
			Market       string            `json:"market"`
			Symbols      []RadarSymbolItem `json:"symbols"`
			TriggerTs    int64             `json:"trigger_ts"`
			EndpointType string            `json:"endpoint_type"`
			TargetURL    string            `json:"target_url"`
			TargetSecret string            `json:"target_secret"`
			TemplateBody string            `json:"template_body"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" || req.RadarID == "" || len(req.Symbols) == 0 {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "user_id, radar_id and symbols required")
			return
		}
		if req.EventType != "radar_exit" {
			req.EventType = "radar_enter"
		}
		if req.TriggerTs <= 0 {
			req.TriggerTs = time.Now().UnixMilli()
		}

		// 多端点直投模式（P3-1 / P3-2）：优先使用显式传入的已鉴权端点配置 + 自定义模板
		if strings.TrimSpace(req.TargetURL) != "" {
			if _, err := secretx.ValidateBaseURL(req.TargetURL); err != nil {
				httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid target_url: "+err.Error())
				return
			}
			epType := req.EndpointType
			if epType == "" {
				epType = req.Channel
			}
			status, latencyMs, err := sendExplicit(
				c.Request.Context(), req.UserID, req.RadarID, req.RadarName, epType,
				req.TargetURL, req.TargetSecret, req.TemplateBody, req.EventType, req.Market,
				req.Symbols, req.TriggerTs,
			)
			if err != nil {
				c.JSON(http.StatusBadGateway, map[string]any{
					"code": 50312,
					"msg":  "radar endpoint failed: " + err.Error(),
					"data": map[string]any{"delivered": false, "status_code": status, "latency_ms": latencyMs, "error": err.Error()},
				})
				return
			}
			httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": status, "latency_ms": latencyMs})
			return
		}

		if store == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "radar store unavailable")
			return
		}
		ch := strings.ToLower(strings.TrimSpace(req.Channel))
		if ch == "" {
			ch = "webhook"
		}

		ctx := c.Request.Context()
		switch ch {
		case "webhook":
			dev, err := store.DeveloperByUser(ctx, req.UserID)
			if err != nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query developer failed")
				return
			}
			if dev == nil || dev.HookURL == "" {
				httpx.GinErr(c, http.StatusBadRequest, 40010, "webhook hook_url not configured")
				return
			}
			safeURL, err := secretx.ValidateBaseURL(dev.HookURL)
			if err != nil {
				httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid hook_url: "+err.Error())
				return
			}
			body, _ := json.Marshal(map[string]any{
				"eventType": req.EventType,
				"radarId":   req.RadarID,
				"radarName": req.RadarName,
				"userId":    req.UserID,
				"market":    req.Market,
				"count":     len(req.Symbols),
				"symbols":   req.Symbols,
				"triggerTs": req.TriggerTs,
			})
			status, latencyMs, err := channel.SendWebhookProbe(
				ctx, channel.WebhookTarget{URL: safeURL, AppSecret: dev.AppSecret}, req.EventType, body,
			)
			if err != nil {
				c.JSON(http.StatusBadGateway, map[string]any{
					"code": 50312,
					"msg":  "radar webhook failed: " + err.Error(),
					"data": map[string]any{"delivered": false, "status_code": status, "latency_ms": latencyMs, "error": err.Error()},
				})
				return
			}
			httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": status, "latency_ms": latencyMs})

		case "feishu", "dd":
			vip, err := store.VipByID(ctx, req.UserID)
			if err != nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query vip failed")
				return
			}
			bind := ""
			sender := fsSender
			if vip != nil {
				if ch == "dd" {
					bind = vip.DingtalkWebhook
					sender = ddSender
				} else {
					bind = vip.FeishuWebhook
				}
			}
			if bind == "" {
				httpx.GinErr(c, http.StatusBadRequest, 40010, ch+" webhook not configured")
				return
			}
			start := time.Now()
			_, err = sender.Send(ctx, channel.OutboundMessage{
				UserID:    req.UserID,
				EventID:   fmt.Sprintf("radar:%s:%d", req.RadarID, req.TriggerTs),
				RuleID:    req.RadarID,
				Recipient: bind,
				Body:      formatRadarSummaryText(req.RadarName, req.EventType, req.Market, req.Symbols, req.TriggerTs),
			})
			latencyMs := time.Since(start).Milliseconds()
			if err != nil {
				c.JSON(http.StatusBadGateway, map[string]any{
					"code": 50312,
					"msg":  "radar im failed: " + err.Error(),
					"data": map[string]any{"delivered": false, "status_code": 0, "latency_ms": latencyMs, "error": err.Error()},
				})
				return
			}
			httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": 200, "latency_ms": latencyMs})

		case "email":
			if mailSender == nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50311, "mail channel unavailable")
				return
			}
			to, err := store.EmailOfUser(ctx, req.UserID)
			if err != nil || to == "" {
				httpx.GinErr(c, http.StatusBadRequest, 40010, "user email not configured")
				return
			}
			start := time.Now()
			_, err = mailSender.Send(ctx, channel.OutboundMessage{
				UserID:    req.UserID,
				EventID:   fmt.Sprintf("radar:%s:%d", req.RadarID, req.TriggerTs),
				RuleID:    req.RadarID,
				Recipient: to,
				Subject:   fmt.Sprintf("【策略雷达】%s（%d 只标的）", req.RadarName, len(req.Symbols)),
				Body:      formatRadarSummaryText(req.RadarName, req.EventType, req.Market, req.Symbols, req.TriggerTs),
			})
			latencyMs := time.Since(start).Milliseconds()
			if err != nil {
				c.JSON(http.StatusBadGateway, map[string]any{
					"code": 50312,
					"msg":  "radar mail failed: " + err.Error(),
					"data": map[string]any{"delivered": false, "status_code": 0, "latency_ms": latencyMs, "error": err.Error()},
				})
				return
			}
			httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": 200, "latency_ms": latencyMs})

		default:
			httpx.GinErr(c, http.StatusBadRequest, 40010, "unsupported channel: "+ch)
		}
	})
}

func buildRadarTemplateVars(name, eventType, market string, items []RadarSymbolItem, tsMs int64) map[string]string {
	var lines []string
	limit := len(items)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		it := items[i]
		lbl := it.Symbol
		if it.Name != "" {
			lbl = it.Name + "(" + it.Symbol + ")"
		}
		lines = append(lines, fmt.Sprintf("%s %.2f (%+.2f%%)", lbl, it.Last, it.Pct))
	}
	vars := map[string]string{
		"radar_name":   name,
		"event_type":   eventType,
		"market":       market,
		"count":        strconv.Itoa(len(items)),
		"symbols_text": strings.Join(lines, "\n"),
		"trigger_time": time.UnixMilli(tsMs).Format("2006-01-02 15:04:05"),
		"first_symbol": "",
		"first_name":   "",
		"first_price":  "",
		"first_pct":    "",
	}
	if len(items) > 0 {
		vars["first_symbol"] = items[0].Symbol
		vars["first_name"] = items[0].Name
		vars["first_price"] = fmt.Sprintf("%.2f", items[0].Last)
		vars["first_pct"] = fmt.Sprintf("%+.2f%%", items[0].Pct)
	}
	return vars
}

func formatRadarSummaryText(name, eventType, market string, items []RadarSymbolItem, tsMs int64) string {
	action := "新入池"
	if eventType == "radar_exit" {
		action = "离池"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "【策略雷达·%s】%s（%s）\n时间：%s\n本次%s %d 只标的：\n",
		action, name, market, time.UnixMilli(tsMs).Format("2006-01-02 15:04:05"), action, len(items))
	limit := len(items)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		it := items[i]
		label := it.Symbol
		if it.Name != "" {
			label = it.Name + "(" + it.Symbol + ")"
		}
		fmt.Fprintf(&sb, "- %s 价 %.2f 涨跌 %+.2f%%", label, it.Last, it.Pct)
		if it.HitReason != "" {
			fmt.Fprintf(&sb, "｜%s", it.HitReason)
		}
		sb.WriteByte('\n')
	}
	if len(items) > limit {
		fmt.Fprintf(&sb, "…其余 %d 只省略\n", len(items)-limit)
	}
	return sb.String()
}

// RegisterHookTest 注册开发者 Webhook 连通性测试端点（POST /internal/v1/hooks/test）。
// 仅按 user_id 查询已配置并完成 SSRF 校验的 hook_url，发送带 v2 签名的 hook_ping 事件并返回对端状态码与耗时。
func RegisterHookTest(r *gin.Engine, devs DeveloperLookup, token string) {
	r.POST("/internal/v1/hooks/test", ginAuth(token), func(c *gin.Context) {
		var req struct {
			UserID string `json:"user_id"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.UserID == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "user_id required")
			return
		}
		if devs == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "developer store unavailable")
			return
		}
		dev, err := devs.DeveloperByUser(c.Request.Context(), req.UserID)
		if err != nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query developer failed")
			return
		}
		if dev == nil || dev.HookURL == "" {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "webhook hook_url not configured")
			return
		}
		safeURL, err := secretx.ValidateBaseURL(dev.HookURL)
		if err != nil {
			httpx.GinErr(c, http.StatusBadRequest, 40010, "invalid hook_url: "+err.Error())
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
			channel.WebhookTarget{URL: safeURL, AppSecret: dev.AppSecret},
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

// ginTraceMiddleware gin 版 trace_id 传播（X-Trace-Id / W3C traceparent 读取，响应头写回）。
func ginTraceMiddleware() gin.HandlerFunc {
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

func registerInternalAPI(r *gin.Engine, p Puller, stats Stats, token string) {
	auth := ginAuth(token)
	internal := r.Group("/internal", auth)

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
