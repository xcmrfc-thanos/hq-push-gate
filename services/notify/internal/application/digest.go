package application

// 短窗口聚合合并推送（Batch Digest）：
//
// 当端点配置 user_webhook_endpoint.batch_window_sec > 0（如 10s）时，
// 窗口内发往同一 (user_id, endpoint_id) 的多条告警/雷达命中聚合为 1 条汇总卡片：
//   - 飞书/钉钉/企微：Markdown 列表摘要
//   - Webhook：结构化 JSON，含 items[] 数组
//
// 窗口到期、条目达到上限（50 条）或停机 Drain 时强制 flush，零丢弃。

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/channel"
)

const (
	digestMaxItems     = 50
	digestFlushTimeout = 15 * time.Second
)

// DigestItem 聚合摘要中的单条告警。
type DigestItem struct {
	EventID   string `json:"eventId"`
	RuleID    string `json:"ruleId"`
	Market    string `json:"market"`
	Symbol    string `json:"symbol"`
	Title     string `json:"title"`
	Detail    string `json:"detail,omitempty"`
	TriggerTs int64  `json:"triggerTs"`
	Summary   string `json:"summary,omitempty"`
}

type digestBucket struct {
	userID     string
	endpointID string
	key        string
	endpoint   *WebhookEndpointRow
	endpointTy string
	items      []DigestItem
	timer      *time.Timer
}

// DigestManager 按 (user_id, endpoint_id) 维护窗口聚合桶。
type DigestManager struct {
	mu      sync.Mutex
	buckets map[string]*digestBucket
	max     int
	flush   func(*digestBucket)
	wg      sync.WaitGroup
}

func newDigestManager(flush func(*digestBucket)) *DigestManager {
	return &DigestManager{
		buckets: make(map[string]*digestBucket),
		max:     digestMaxItems,
		flush:   flush,
	}
}

func digestKey(userID, endpointID string) string {
	return userID + "\x00" + endpointID
}

// Add 将单条告警加入 (user, endpoint) 聚合桶；窗口到期或达到上限立即 flush。
func (m *DigestManager) Add(userID, endpointID string, ep *WebhookEndpointRow, endpointType string, item DigestItem) {
	if m == nil || ep == nil || endpointID == "" {
		return
	}
	windowSec := ep.BatchWindowSec
	if windowSec <= 0 {
		windowSec = 10
	}
	window := time.Duration(windowSec) * time.Second
	key := digestKey(userID, endpointID)

	var flushBucket *digestBucket
	m.mu.Lock()
	b := m.buckets[key]
	if b == nil {
		epCopy := *ep
		b = &digestBucket{
			userID: userID, endpointID: endpointID, key: key,
			endpoint: &epCopy, endpointTy: endpointType,
		}
		m.buckets[key] = b
		b.timer = time.AfterFunc(window, func() { m.flushKey(key) })
	}
	b.items = append(b.items, item)
	if len(b.items) >= m.max {
		delete(m.buckets, key)
		if b.timer != nil {
			b.timer.Stop()
		}
		m.wg.Add(1)
		flushBucket = b
	}
	m.mu.Unlock()

	if flushBucket != nil {
		defer m.wg.Done()
		m.flush(flushBucket)
	}
}

// flushKey 由窗口定时器触发：仅当桶仍存在时原子摘除后 flush。
func (m *DigestManager) flushKey(key string) {
	m.mu.Lock()
	b := m.buckets[key]
	if b != nil {
		delete(m.buckets, key)
		m.wg.Add(1)
	}
	m.mu.Unlock()
	if b == nil {
		return
	}
	defer m.wg.Done()
	m.flush(b)
}

// FlushAll 强制 flush 所有聚合桶（停机 Drain / 优雅关闭零丢弃）；按 key 排序保证确定性。
func (m *DigestManager) FlushAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if len(m.buckets) == 0 {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	keys := make([]string, 0, len(m.buckets))
	for k := range m.buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	pending := make([]*digestBucket, 0, len(keys))
	for _, k := range keys {
		b := m.buckets[k]
		if b.timer != nil {
			b.timer.Stop()
		}
		m.wg.Add(1)
		pending = append(pending, b)
	}
	m.buckets = make(map[string]*digestBucket)
	m.mu.Unlock()

	for _, b := range pending {
		m.flush(b)
		m.wg.Done()
	}
	m.wg.Wait()
}

func (d *Dispatcher) enqueueDigest(delivery *hqv1.AlertDelivery, ruleID string, ep *WebhookEndpointRow, rendered string) {
	if d.digest == nil || delivery == nil || ep == nil {
		return
	}
	triggerTs := delivery.TriggerTs
	if triggerTs <= 0 {
		triggerTs = d.nowTime().UnixMilli()
	}
	item := DigestItem{
		EventID:   delivery.EventId,
		RuleID:    ruleID,
		Market:    delivery.Market.String(),
		Symbol:    delivery.Symbol,
		Title:     delivery.Title,
		Detail:    delivery.DetailJson,
		TriggerTs: triggerTs,
		Summary:   strings.TrimSpace(rendered),
	}
	d.digest.Add(delivery.UserId, ep.ID, ep, ep.EndpointType, item)
}

// flushDigestBucket 将聚合桶格式化为 1 条摘要卡片并投递。
func (d *Dispatcher) flushDigestBucket(b *digestBucket) {
	if b == nil || b.endpoint == nil || len(b.items) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), digestFlushTimeout)
	defer cancel()

	ep := b.endpoint
	epType := strings.ToLower(strings.TrimSpace(b.endpointTy))
	if epType == "" {
		epType = strings.ToLower(strings.TrimSpace(ep.EndpointType))
	}
	if epType == "" {
		epType = "webhook"
	}
	first := b.items[0]
	eventID := fmt.Sprintf("digest:%s:%d:%d", b.endpointID, first.TriggerTs, len(b.items))
	ruleID := first.RuleID

	switch epType {
	case "webhook":
		safeURL, err := secretx.ValidateBaseURL(ep.URL)
		if err != nil {
			d.log.Warn("digest endpoint url rejected", "endpoint_id", ep.ID, "err", err)
			return
		}
		payload, err := json.Marshal(digestWebhookPayload(b, eventID))
		if err != nil {
			d.log.Error("marshal digest webhook body failed", "endpoint_id", ep.ID, "err", err)
			return
		}
		d.sendTrackedEndpoint(ctx, ep, "webhook",
			channel.NewWebhookSender(channel.WebhookTarget{URL: safeURL, AppSecret: ep.Secret}),
			channel.OutboundMessage{
				UserID: b.userID, EventID: eventID, RuleID: ruleID,
				Recipient: safeURL, Body: string(payload),
			}, true)
	case "feishu", "dd", "wecom":
		target := channel.IMTarget{URL: ep.URL, Secret: ep.Secret}
		sender := d.imSender(epType, target.URL)
		d.sendTrackedEndpoint(ctx, ep, epType, sender, channel.OutboundMessage{
			UserID: b.userID, EventID: eventID, RuleID: ruleID,
			Recipient: target.URL, Body: formatDigestMarkdown(b.items), IMTarget: &target,
		}, true)
	default:
		d.log.Warn("unsupported digest endpoint type, skipped", "endpoint_id", ep.ID, "endpoint_type", epType)
	}
}

func digestWebhookPayload(b *digestBucket, eventID string) map[string]any {
	return map[string]any{
		"eventType":  "alarm_digest",
		"type":       "alarm_digest",
		"eventId":    eventID,
		"userId":     b.userID,
		"endpointId": b.endpointID,
		"count":      len(b.items),
		"items":      b.items,
		"triggerTs":  b.items[0].TriggerTs,
	}
}

// formatDigestMarkdown 生成飞书/钉钉/企微 Markdown 列表摘要卡片。
func formatDigestMarkdown(items []DigestItem) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "## 行情告警汇总（%d 条）\n", len(items))
	for _, it := range items {
		ts := time.UnixMilli(it.TriggerTs).Format("15:04:05")
		line := strings.TrimSpace(it.Title)
		if it.Summary != "" && it.Summary != line {
			line = strings.TrimSpace(it.Summary)
		}
		line = strings.ReplaceAll(line, "\n", " ")
		if line == "" {
			line = it.Symbol
		}
		fmt.Fprintf(&sb, "- [%s] %s %s：%s\n", ts, it.Market, it.Symbol, line)
	}
	return sb.String()
}
