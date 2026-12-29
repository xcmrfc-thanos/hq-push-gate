package application

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

const (
	digestMaxItems     = 50
	digestFlushTimeout = 15 * time.Second
	digestWorkerCount  = 8
	digestQueueSize    = 256
)

// DigestItem 短窗口聚合摘要中的单条告警记录。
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

// DigestManager 按 (user_id, endpoint_id) 维护短窗口聚合桶，通过有界 worker 池执行到期刷出，
// 支持满 50 条即时刷出与停机 Drain 零丢弃。
type DigestManager struct {
	mu          sync.Mutex
	buckets     map[string]*digestBucket
	max         int
	flush       func(*digestBucket)
	jobs        chan *digestBucket
	workersOnce sync.Once
	workersWG   sync.WaitGroup
	wg          sync.WaitGroup
	stopped     bool
}

func newDigestManager(flush func(*digestBucket)) *DigestManager {
	return &DigestManager{
		buckets: make(map[string]*digestBucket),
		max:     digestMaxItems,
		flush:   flush,
		jobs:    make(chan *digestBucket, digestQueueSize),
	}
}

func (m *DigestManager) ensureWorkers() {
	m.workersOnce.Do(func() {
		for i := 0; i < digestWorkerCount; i++ {
			m.workersWG.Add(1)
			go func() {
				defer m.workersWG.Done()
				for b := range m.jobs {
					m.flush(b)
					m.wg.Done()
				}
			}()
		}
	})
}

func digestKey(userID, endpointID string) string {
	return userID + "\x00" + endpointID
}

// Add 将单条告警加入 (user_id, endpoint_id) 聚合桶；窗口到期或达到上限立即触发刷出。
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

func (m *DigestManager) flushKey(key string) {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	b := m.buckets[key]
	if b != nil {
		delete(m.buckets, key)
		m.wg.Add(1)
		m.ensureWorkers()
	}
	m.mu.Unlock()
	if b == nil {
		return
	}
	m.jobs <- b
}

// FlushAll 强制刷出全部待发送聚合桶并等待在途 worker 完成（供优雅停机 Drain 调用，零丢弃）。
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

// Stop 刷出全部残留聚合桶并关闭后台 worker 池（仅在进程停机 Wait 阶段调用）。
func (m *DigestManager) Stop() {
	if m == nil {
		return
	}
	m.FlushAll()
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return
	}
	m.stopped = true
	close(m.jobs)
	m.mu.Unlock()
	m.workersWG.Wait()
}

func (d *Dispatcher) flushDigestBucket(b *digestBucket) {
	if b == nil || b.endpoint == nil || len(b.items) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), digestFlushTimeout)
	defer cancel()

	ep := b.endpoint
	epType := channel.NormalizeChannelName(b.endpointTy)
	if epType == "" {
		epType = channel.NormalizeChannelName(ep.EndpointType)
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
		_, _ = d.pipeline.Deliver(ctx, &DeliveryRequest{
			Channel:    "webhook",
			CountQuota: true,
			Endpoint:   ep,
			FlushNow:   true,
			Message: channel.OutboundMessage{
				UserID:        b.userID,
				EventID:       eventID,
				RuleID:        ruleID,
				EventType:     "alarm_digest",
				Recipient:     safeURL,
				Body:          string(payload),
				WebhookTarget: &channel.WebhookTarget{URL: safeURL, AppSecret: ep.Secret},
			},
		})
	case "feishu", "dingtalk", "wecom":
		target := channel.IMTarget{URL: ep.URL, Secret: ep.Secret}
		_, _ = d.pipeline.Deliver(ctx, &DeliveryRequest{
			Channel:    epType,
			CountQuota: true,
			Endpoint:   ep,
			FlushNow:   true,
			Message: channel.OutboundMessage{
				UserID:    b.userID,
				EventID:   eventID,
				RuleID:    ruleID,
				Recipient: target.URL,
				Body:      formatDigestMarkdown(b.items),
				IMTarget:  &target,
			},
		})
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
