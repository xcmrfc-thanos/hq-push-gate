package channel

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/secretx"
)

// IMTarget 结构化 IM 群机器人出站目标（替代旧式 URL|secret 拼接，避免密钥含 "|" 时被截断）。
type IMTarget struct {
	URL     string // 机器人 HTTPS Webhook 地址
	Secret  string // 可选加签密钥
	Keyword string // 可选自定义关键词
}

// IMSender 钉钉（dingtalk）/ 飞书（feishu）/ 企微（wecom）群机器人统一发送策略。
type IMSender struct {
	client  *http.Client
	channel string // dingtalk | feishu | wecom
}

// NewIMSender 创建指定 IM 渠道（feishu / dingtalk / dd / wecom）的发送策略；
// 底层出站客户端启用 SSRF 防护与禁重定向（见 docs/architecture/05-security-and-api.md）。
func NewIMSender(channelName string) *IMSender {
	return &IMSender{
		client:  secretx.SafeHTTPClient(10 * time.Second),
		channel: NormalizeChannelName(channelName),
	}
}

// Name 返回规范化的 IM 渠道名（feishu / dingtalk / wecom）。
func (s *IMSender) Name() string { return s.channel }

// Send 将消息发送至结构化 IMTarget；缺少目标或目标不合规时返回 ErrChannelUnavailable。
func (s *IMSender) Send(ctx context.Context, msg OutboundMessage) (string, error) {
	var in IMTarget
	if msg.IMTarget != nil {
		in = *msg.IMTarget
	} else if strings.TrimSpace(msg.Recipient) != "" {
		in = IMTarget{URL: msg.Recipient}
	} else {
		return "", fmt.Errorf("%w: im target empty", ErrChannelUnavailable)
	}
	target, err := resolveIMTarget(in)
	if err != nil {
		return "", err
	}
	if err := s.sendTarget(ctx, target, msg.Body); err != nil {
		return "", err
	}
	return s.channel + ":ok", nil
}

func resolveIMTarget(in IMTarget) (IMTarget, error) {
	rawURL := strings.TrimSpace(in.URL)
	if rawURL == "" {
		return IMTarget{}, fmt.Errorf("%w: empty webhook url", ErrChannelUnavailable)
	}
	if !strings.HasPrefix(rawURL, "https://") {
		return IMTarget{}, fmt.Errorf("%w: webhook url must be https", ErrChannelUnavailable)
	}
	safe, err := secretx.ValidateBaseURL(rawURL)
	if err != nil {
		return IMTarget{}, fmt.Errorf("%w: %v", ErrChannelUnavailable, err)
	}
	return IMTarget{
		URL:     safe,
		Secret:  in.Secret,
		Keyword: strings.TrimSpace(in.Keyword),
	}, nil
}

func signDingtalk(secret string, tsMs int64) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d\n%s", tsMs, secret)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func signFeishu(secret string, tsSec int64) string {
	mac := hmac.New(sha256.New, []byte(fmt.Sprintf("%d\n%s", tsSec, secret)))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (s *IMSender) sendTarget(ctx context.Context, t IMTarget, text string) error {
	if t.Keyword != "" && !strings.Contains(text, t.Keyword) {
		text = t.Keyword + " " + text
	}
	endpoint := t.URL
	var (
		payload []byte
		err     error
	)
	switch s.channel {
	case "feishu":
		body := map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		}
		if t.Secret != "" {
			tsSec := time.Now().Unix()
			body["timestamp"] = strconv.FormatInt(tsSec, 10)
			body["sign"] = signFeishu(t.Secret, tsSec)
		}
		payload, err = json.Marshal(body)
	case "wecom":
		payload, err = json.Marshal(map[string]any{
			"msgtype":  "markdown",
			"markdown": map[string]string{"content": text},
		})
	default: // dingtalk
		if t.Secret != "" {
			tsMs := time.Now().UnixMilli()
			sep := "&"
			if !strings.Contains(endpoint, "?") {
				sep = "?"
			}
			endpoint = fmt.Sprintf("%s%stimestamp=%d&sign=%s", endpoint, sep, tsMs, url.QueryEscape(signDingtalk(t.Secret, tsMs)))
		}
		payload, err = json.Marshal(map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		})
	}
	if err != nil {
		return fmt.Errorf("marshal im payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(payload)))
	if err != nil {
		return fmt.Errorf("im request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("im post: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("im http %d", resp.StatusCode)
	}
	var biz struct {
		ErrCode int    `json:"errcode"`
		Code    int    `json:"code"`
		ErrMsg  string `json:"errmsg"`
		Msg     string `json:"msg"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBodyBytes)).Decode(&biz); err != nil {
		return fmt.Errorf("im decode response: %w", err)
	}
	if biz.ErrCode != 0 {
		return fmt.Errorf("dingtalk errcode=%d %s", biz.ErrCode, biz.ErrMsg)
	}
	if biz.Code != 0 {
		return fmt.Errorf("feishu code=%d %s", biz.Code, biz.Msg)
	}
	return nil
}
