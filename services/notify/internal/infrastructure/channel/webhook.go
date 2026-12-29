package channel

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/secretx"
)

// WebhookTarget Webhook 出站回调目标。
type WebhookTarget struct {
	URL       string // HTTPS 回调地址
	AppSecret string // 可选 HMAC-SHA256 防重放签名密钥
}

// webhookHTTP 包级共享出站 HTTP 客户端：复用连接池、禁止重定向并经 SafeDialContext 防护 SSRF
// （规范见 docs/architecture/05-security-and-api.md）。
var webhookHTTP = secretx.SafeHTTPClient(10 * time.Second)

// SendWebhookProbe 发送带 v2 防重放签名的 Webhook POST 请求并返回状态码与耗时（ms）。
// 签名内容为 ts + "." + nonce + "." + sha256Hex(body)；仅 2xx 视为成功，响应体会完整排空以复用 keep-alive。
func SendWebhookProbe(ctx context.Context, target WebhookTarget, eventType string, body []byte) (int, int64, error) {
	if !strings.HasPrefix(target.URL, "https://") {
		return 0, 0, fmt.Errorf("%w: webhook url must be https", ErrChannelUnavailable)
	}
	if eventType == "" {
		eventType = "alarm_event"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Event-Type", eventType)
	if target.AppSecret != "" {
		ts := fmt.Sprintf("%d", time.Now().UnixMilli())
		nonce := newNonce()
		bodySum := sha256.Sum256(body)
		mac := hmac.New(sha256.New, []byte(target.AppSecret))
		mac.Write([]byte(ts + "." + nonce + "." + hex.EncodeToString(bodySum[:])))
		sig := hex.EncodeToString(mac.Sum(nil))
		req.Header.Set("X-Hook-Sign", "sha256="+sig)
		req.Header.Set("X-Hook-Timestamp", ts)
		req.Header.Set("X-Hook-Nonce", nonce)
		req.Header.Set("X-Hook-Version", "2")
	}

	start := time.Now()
	resp, err := webhookHTTP.Do(req)
	latencyMs := time.Since(start).Milliseconds()
	if err != nil {
		return 0, latencyMs, err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, latencyMs, fmt.Errorf("webhook http %d", resp.StatusCode)
	}
	return resp.StatusCode, latencyMs, nil
}

// SendWebhook 发送默认 alarm_event 类型的签名 Webhook 请求。
func SendWebhook(ctx context.Context, target WebhookTarget, body []byte) error {
	_, _, err := SendWebhookProbe(ctx, target, "alarm_event", body)
	return err
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// WebhookSender Webhook 渠道发送策略；优先从 OutboundMessage.WebhookTarget 读取动态目标，
// 支持单例注册在 SenderRegistry 中复用。
type WebhookSender struct {
	defaultTarget WebhookTarget
}

// NewWebhookSender 创建 Webhook 发送策略；target 可留空以按消息动态指定目标。
func NewWebhookSender(target WebhookTarget) *WebhookSender {
	return &WebhookSender{defaultTarget: target}
}

// Name 返回渠道名 webhook。
func (s *WebhookSender) Name() string { return "webhook" }

// Send 将消息体发送至目标 Webhook 地址并返回对账标识。
func (s *WebhookSender) Send(ctx context.Context, msg OutboundMessage) (string, error) {
	target := s.defaultTarget
	if msg.WebhookTarget != nil {
		target = *msg.WebhookTarget
	} else if target.URL == "" && strings.TrimSpace(msg.Recipient) != "" {
		target.URL = strings.TrimSpace(msg.Recipient)
	}
	if target.URL == "" {
		return "", fmt.Errorf("%w: webhook target empty", ErrChannelUnavailable)
	}
	if _, _, err := SendWebhookProbe(ctx, target, msg.EventType, []byte(msg.Body)); err != nil {
		return "", err
	}
	return "webhook:" + msg.EventID, nil
}
