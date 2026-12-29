package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/domain"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

// RadarStore 策略雷达 Hook 推送所需的用户信息与多端点读取接口。
type RadarStore interface {
	WebhookEndpointsByUser(ctx context.Context, userID string) ([]*application.WebhookEndpointRow, error)
	EmailOfUser(ctx context.Context, userID string) (string, error)
}

// RadarSymbolItem 策略雷达入池/离池标的快照（复用领域层统一结构体）。
type RadarSymbolItem = domain.RadarSymbolSnapshot

// RadarHookDeps 策略雷达 Hook 的可选基础设施依赖（熔断器、渠道注册表、日志器）。
type RadarHookDeps struct {
	Breaker  *channel.CircuitBreaker
	Registry *channel.SenderRegistry
	Log      *slog.Logger
}

// RegisterRadarHook 注册策略雷达动态池推送（POST /internal/v1/hooks/radar）与
// 多端点连通性测试（POST /internal/v1/hooks/endpoint-test），统一复用 12 变量模板渲染器与渠道策略注册表。
func RegisterRadarHook(r *gin.Engine, store RadarStore, mailSender channel.ChannelSender, token string, deps ...RadarHookDeps) {
	breaker := channel.NewCircuitBreaker(nil, channel.Limits{})
	log := slog.Default()
	var reg *channel.SenderRegistry
	if len(deps) > 0 {
		if deps[0].Breaker != nil {
			breaker = deps[0].Breaker
		}
		if deps[0].Log != nil {
			log = deps[0].Log
		}
		reg = deps[0].Registry
	}
	if reg == nil {
		reg = channel.NewSenderRegistry(
			channel.NewIMSender("dingtalk"),
			channel.NewIMSender("feishu"),
			channel.NewIMSender("wecom"),
		)
	}
	renderer := domain.NewTemplateRenderer()

	sendExplicit := func(ctx context.Context, userID, radarID, radarName, epType, targetURL, targetSecret,
		templateBody, eventType, market string, items []RadarSymbolItem, triggerTs int64) (int, int64, error) {
		safeURL, err := secretx.ValidateBaseURL(targetURL)
		if err != nil {
			return 0, 0, fmt.Errorf("invalid url: %w", err)
		}
		vars := domain.BuildRadarTemplateVars(radarName, eventType, market, items, triggerTs)
		renderedText := formatRadarSummaryText(radarName, eventType, market, items, triggerTs)
		if strings.TrimSpace(templateBody) != "" {
			renderedText = renderer.Render(templateBody, vars)
		}
		eventID := fmt.Sprintf("radar:%s:%d", radarID, triggerTs)
		ep := channel.NormalizeChannelName(epType)

		switch ep {
		case "webhook":
			var body []byte
			if strings.TrimSpace(templateBody) != "" && json.Valid([]byte(renderedText)) {
				body = []byte(renderedText)
			} else {
				body, _ = json.Marshal(map[string]any{
					"eventType": eventType, "radarId": radarID, "radarName": radarName,
					"userId": userID, "market": market, "count": len(items),
					"symbols": items, "summary": renderedText, "triggerTs": triggerTs,
				})
			}
			return radarSend(ctx, radarSendOpts{
				store: store, breaker: breaker, log: log,
				userID: userID, eventID: eventID, ruleID: radarID,
				channelName: "webhook", provider: "webhook", recipient: safeURL,
				operation: func(c context.Context) (int, int64, string, error) {
					status, latency, err := channel.SendWebhookProbe(
						c, channel.WebhookTarget{URL: safeURL, AppSecret: targetSecret}, eventType, body,
					)
					return status, latency, "", err
				},
			})
		case "feishu", "dingtalk", "wecom":
			sender, ok := reg.Get(ep)
			if !ok {
				return 0, 0, fmt.Errorf("unsupported endpoint_type: %s", epType)
			}
			imTarget := channel.IMTarget{URL: safeURL, Secret: targetSecret}
			return radarSend(ctx, radarSendOpts{
				store: store, breaker: breaker, log: log,
				userID: userID, eventID: eventID, ruleID: radarID,
				channelName: ep, provider: ep, recipient: safeURL,
				operation: func(c context.Context) (int, int64, string, error) {
					start := time.Now()
					msgID, sendErr := sender.Send(c, channel.OutboundMessage{
						UserID: userID, EventID: eventID, RuleID: radarID,
						Recipient: safeURL, IMTarget: &imTarget, Body: renderedText,
					})
					latency := time.Since(start).Milliseconds()
					if sendErr != nil {
						return 0, latency, msgID, sendErr
					}
					return http.StatusOK, latency, msgID, nil
				},
			})
		default:
			return 0, 0, fmt.Errorf("unsupported endpoint_type: %s", epType)
		}
	}

	auth := httpx.GinInternalAuth(token)
	limitBody := httpx.MaxBodyMiddleware(maxInternalBodyBytes)

	r.POST("/internal/v1/hooks/endpoint-test", auth, limitBody, func(c *gin.Context) {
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
		epType := channel.NormalizeChannelName(req.EndpointType)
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
		writeRadarResponse(c, "endpoint test failed", status, latencyMs, err)
	})

	r.POST("/internal/v1/hooks/radar", auth, limitBody, func(c *gin.Context) {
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
			writeRadarResponse(c, "radar endpoint failed", status, latencyMs, err)
			return
		}

		if store == nil {
			httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "radar store unavailable")
			return
		}
		ch := channel.NormalizeChannelName(req.Channel)
		if ch == "" {
			ch = "webhook"
		}
		ctx := c.Request.Context()
		eventID := fmt.Sprintf("radar:%s:%d", req.RadarID, req.TriggerTs)

		switch ch {
		case "webhook", "feishu", "dingtalk", "wecom":
			ep, err := firstEndpointByType(ctx, store, req.UserID, ch)
			if err != nil {
				httpx.GinErr(c, http.StatusServiceUnavailable, 50313, "query endpoints failed")
				return
			}
			if ep == nil {
				httpx.GinErr(c, http.StatusBadRequest, 40010, ch+" endpoint not configured")
				return
			}
			status, latencyMs, err := sendExplicit(
				ctx, req.UserID, req.RadarID, req.RadarName, ch,
				ep.URL, ep.Secret, ep.TemplateBody, req.EventType, req.Market, req.Symbols, req.TriggerTs,
			)
			writeRadarResponse(c, "radar endpoint failed", status, latencyMs, err)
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
			text := formatRadarSummaryText(req.RadarName, req.EventType, req.Market, req.Symbols, req.TriggerTs)
			status, latencyMs, err := radarSend(ctx, radarSendOpts{
				store: store, breaker: breaker, log: log,
				userID: req.UserID, eventID: eventID, ruleID: req.RadarID,
				channelName: "mail", provider: "mail", recipient: to,
				operation: func(c context.Context) (int, int64, string, error) {
					start := time.Now()
					msgID, sendErr := mailSender.Send(c, channel.OutboundMessage{
						UserID: req.UserID, EventID: eventID, RuleID: req.RadarID,
						Recipient: to, Subject: fmt.Sprintf("【策略雷达】%s（%d 只标的）", req.RadarName, len(req.Symbols)), Body: text,
					})
					lat := time.Since(start).Milliseconds()
					if sendErr != nil {
						return 0, lat, msgID, sendErr
					}
					return http.StatusOK, lat, msgID, nil
				},
			})
			writeRadarResponse(c, "radar mail failed", status, latencyMs, err)
		default:
			httpx.GinErr(c, http.StatusBadRequest, 40010, "unsupported channel: "+ch)
		}
	})
}
