package application

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/domain"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

func (d *Dispatcher) dispatchMultiEndpoints(ctx context.Context, delivery *hqv1.AlertDelivery, vip *VipRow,
	ruleID, endpointIDsJSON, prefer string) (pushed bool, quietSkipped bool) {
	explicit := strings.TrimSpace(endpointIDsJSON) != ""
	var allow map[string]bool
	var typeFilter string

	if explicit {
		var ids []string
		if err := json.Unmarshal([]byte(endpointIDsJSON), &ids); err != nil {
			d.log.Warn("invalid endpoint_ids_json, skip endpoint dispatch", "rule_id", ruleID, "err", err)
			return false, false
		}
		allow = make(map[string]bool, len(ids))
		for _, id := range ids {
			if id = strings.TrimSpace(id); id != "" {
				allow[id] = true
			}
		}
	} else {
		switch prefer {
		case "webhook", "wecom":
			// 推送全部已启用端点
		case "dingtalk", "feishu":
			if !d.flagEnabled("notify_im_dispatch", delivery.UserId) {
				return false, false
			}
			typeFilter = prefer
		default:
			dev, derr := d.store.DeveloperByUser(ctx, delivery.UserId)
			if derr != nil || dev == nil || dev.PushMode != "webhook" {
				return false, false
			}
		}
	}

	if typeFilter == "" && !d.flagEnabled("notify_webhook_dispatch", delivery.UserId) {
		d.degrad.WithLabelValues("feature_flag").Inc()
		return false, false
	}

	rows, err := d.store.WebhookEndpointsByUser(ctx, delivery.UserId)
	if err != nil {
		d.log.Error("query webhook endpoints failed", "user_id", delivery.UserId, "err", err)
		return false, false
	}
	if len(rows) == 0 {
		return false, false
	}

	triggerMs := delivery.TriggerTs
	if triggerMs <= 0 {
		triggerMs = d.nowTime().UnixMilli()
	}
	vars := domain.BuildRuleTemplateVars(delivery.Market.String(), delivery.Symbol, delivery.Title, delivery.DetailJson, triggerMs)
	defaultText := fmt.Sprintf("【行情告警】%s %s\n触发时间：%s\n标题：%s\n详情：%s\n",
		vars.Market, vars.Symbol, vars.TriggerTime, vars.Title, vars.Detail)

	for _, ep := range rows {
		if ep == nil || (allow != nil && !allow[ep.ID]) {
			continue
		}
		epType := channel.NormalizeChannelName(ep.EndpointType)
		if epType == "" {
			epType = "webhook"
		}
		if typeFilter != "" && epType != typeFilter {
			continue
		}
		if ep.TradingHoursOnly && !isMarketTradingHours(delivery.Market.String(), d.nowTime()) {
			continue
		}
		rendered := defaultText
		if strings.TrimSpace(ep.TemplateBody) != "" {
			rendered = d.renderer.Render(ep.TemplateBody, vars)
		}
		item := &DigestItem{
			EventID: delivery.EventId, RuleID: ruleID, Market: delivery.Market.String(),
			Symbol: delivery.Symbol, Title: delivery.Title, Detail: delivery.DetailJson,
			TriggerTs: triggerMs, Summary: strings.TrimSpace(rendered),
		}
		req, ok := d.buildEndpointRequest(delivery, vip, ep, epType, ruleID, rendered, item)
		if !ok {
			continue
		}
		res, _ := d.pipeline.Deliver(ctx, req)
		if res.Skipped {
			if res.SkipReason == "quiet_hours_endpoint" {
				quietSkipped = true
			}
			continue
		}
		pushed = true
	}
	return pushed, quietSkipped
}

func (d *Dispatcher) buildEndpointRequest(delivery *hqv1.AlertDelivery, vip *VipRow, ep *WebhookEndpointRow,
	epType, ruleID, rendered string, item *DigestItem) (*DeliveryRequest, bool) {
	switch epType {
	case "webhook":
		safeURL, err := secretx.ValidateBaseURL(ep.URL)
		if err != nil {
			d.log.Warn("endpoint url rejected", "endpoint_id", ep.ID, "err", err)
			return nil, false
		}
		body := rendered
		if !json.Valid([]byte(body)) {
			raw := alarmEventBody(delivery, ruleID)
			if raw == nil {
				return nil, false
			}
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err == nil {
				obj["summary"] = rendered
				if b, merr := json.Marshal(obj); merr == nil {
					body = string(b)
				} else {
					body = string(raw)
				}
			} else {
				body = string(raw)
			}
		}
		return &DeliveryRequest{
			Channel: "webhook", CountQuota: true, Endpoint: ep, Vip: vip, DigestItem: item,
			Message: channel.OutboundMessage{
				UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
				EventType: "alarm_event", Recipient: safeURL, Body: body,
				WebhookTarget: &channel.WebhookTarget{URL: safeURL, AppSecret: ep.Secret},
			},
		}, true
	case "feishu", "dingtalk", "wecom":
		target := channel.IMTarget{URL: ep.URL, Secret: ep.Secret}
		return &DeliveryRequest{
			Channel: epType, CountQuota: true, Endpoint: ep, Vip: vip, DigestItem: item,
			Message: channel.OutboundMessage{
				UserID: delivery.UserId, EventID: delivery.EventId, RuleID: ruleID,
				Recipient: target.URL, Body: rendered, IMTarget: &target,
			},
		}, true
	default:
		d.log.Warn("unsupported endpoint type, skipped", "endpoint_id", ep.ID, "endpoint_type", epType)
		return nil, false
	}
}

func alarmEventBody(delivery *hqv1.AlertDelivery, ruleID string) []byte {
	detail := json.RawMessage(delivery.DetailJson)
	if !json.Valid(detail) {
		detail = json.RawMessage("null")
	}
	body, err := json.Marshal(map[string]any{
		"eventType": "alarm_event",
		"eventId":   delivery.EventId,
		"ruleId":    ruleID,
		"userId":    delivery.UserId,
		"market":    delivery.Market.String(),
		"symbol":    delivery.Symbol,
		"title":     delivery.Title,
		"detail":    detail,
		"triggerTs": delivery.TriggerTs,
	})
	if err != nil {
		return nil
	}
	return body
}

func isMarketTradingHours(market string, now time.Time) bool {
	switch strings.ToUpper(strings.TrimSpace(market)) {
	case "CRYPTO":
		return true
	case "HK":
		return inWindows(now.In(loadLoc("Asia/Hong_Kong", 8*3600)), [][4]int{{9, 30, 12, 0}, {13, 0, 16, 0}})
	case "US":
		return inWindows(now.In(loadLoc("America/New_York", -5*3600)), [][4]int{{9, 30, 16, 0}})
	default:
		return inWindows(now.In(loadLoc("Asia/Shanghai", 8*3600)), [][4]int{{9, 25, 11, 30}, {13, 0, 15, 0}})
	}
}

func loadLoc(name string, fallbackOffset int) *time.Location {
	if loc, err := time.LoadLocation(name); err == nil {
		return loc
	}
	return time.FixedZone(name, fallbackOffset)
}

func inWindows(t time.Time, windows [][4]int) bool {
	if t.Weekday() == time.Saturday || t.Weekday() == time.Sunday {
		return false
	}
	mins := t.Hour()*60 + t.Minute()
	for _, w := range windows {
		if mins >= w[0]*60+w[1] && mins <= w[2]*60+w[3] {
			return true
		}
	}
	return false
}

func normalizePrefer(v string) string {
	switch channel.NormalizeChannelName(v) {
	case "sms", "email", "dingtalk", "feishu", "webhook", "wecom":
		return channel.NormalizeChannelName(v)
	default:
		return ""
	}
}

func smsTemplateParam(delivery *hqv1.AlertDelivery) string {
	b, err := json.Marshal(map[string]any{
		"symbol": delivery.Symbol,
		"title":  delivery.Title,
		"market": delivery.Market.String(),
	})
	if err != nil {
		return "{}"
	}
	return string(b)
}

func majorRate(detailJSON string) float64 {
	var v struct {
		ChangeRate float64 `json:"changeRate"`
	}
	if err := json.Unmarshal([]byte(detailJSON), &v); err != nil {
		return 0
	}
	if v.ChangeRate < 0 {
		return -v.ChangeRate
	}
	return v.ChangeRate
}
