package channel

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hqpush/gate/packages/secretx"
)

const defaultAliyunSMSEndpoint = "https://dysmsapi.aliyuncs.com"

// SmsConfig 短信通道配置（优先由 ConfigProvider 从数据库加载，环境变量兜底）。
type SmsConfig struct {
	Provider        string
	AccessKeyID     string
	AccessKeySecret string
	SignName        string
	TemplateCode    string
	Endpoint        string
}

func (c SmsConfig) configured() bool {
	return c.AccessKeyID != "" && c.AccessKeySecret != "" && c.SignName != "" && c.TemplateCode != ""
}

// SmsLookup 短信配置热加载接口。
type SmsLookup interface {
	SMS(ctx context.Context) (SmsConfig, bool)
}

// SmsProvider 短信服务商发送策略接口，支持按服务商名称扩展注册。
type SmsProvider interface {
	Name() string
	Send(ctx context.Context, cfg SmsConfig, msg OutboundMessage) (string, error)
}

// SmsProviderRegistry 短信服务商策略注册表。
type SmsProviderRegistry struct {
	mu        sync.RWMutex
	providers map[string]SmsProvider
}

// NewSmsProviderRegistry 创建短信服务商注册表并注册给定策略。
func NewSmsProviderRegistry(providers ...SmsProvider) *SmsProviderRegistry {
	reg := &SmsProviderRegistry{providers: make(map[string]SmsProvider, len(providers))}
	for _, p := range providers {
		if p != nil {
			reg.Register(p.Name(), p)
		}
	}
	return reg
}

// Register 注册指定名称的短信服务商实现。
func (r *SmsProviderRegistry) Register(name string, p SmsProvider) {
	if r == nil || p == nil {
		return
	}
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return
	}
	r.mu.Lock()
	r.providers[key] = p
	r.mu.Unlock()
}

// Get 按服务商名称查询已注册实现。
func (r *SmsProviderRegistry) Get(name string) (SmsProvider, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	p, ok := r.providers[strings.ToLower(strings.TrimSpace(name))]
	r.mu.RUnlock()
	return p, ok
}

// AliyunSmsProvider 阿里云短信（dysmsapi）RPC 签名发送实现。
type AliyunSmsProvider struct {
	hc *http.Client
}

// NewAliyunSmsProvider 构造阿里云短信发送策略；hc 为 nil 时使用带 SSRF 防护的 SafeHTTPClient。
func NewAliyunSmsProvider(hc *http.Client) *AliyunSmsProvider {
	if hc == nil {
		hc = secretx.SafeHTTPClient(10 * time.Second)
	}
	return &AliyunSmsProvider{hc: hc}
}

// Name 返回服务商名 aliyun。
func (p *AliyunSmsProvider) Name() string { return "aliyun" }

// Send 按阿里云 RPC 协议（RFC3986 百分比编码 + HMAC-SHA1）发送短信并校验回执 JSON。
func (p *AliyunSmsProvider) Send(ctx context.Context, cfg SmsConfig, msg OutboundMessage) (string, error) {
	endpointBase := strings.TrimRight(cfg.Endpoint, "/")
	if endpointBase == "" {
		endpointBase = defaultAliyunSMSEndpoint
	}
	params := map[string]string{
		"AccessKeyId":      cfg.AccessKeyID,
		"Action":           "SendSms",
		"Format":           "JSON",
		"PhoneNumbers":     msg.Recipient,
		"RegionId":         "cn-hangzhou",
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   fmt.Sprintf("%d", time.Now().UnixNano()),
		"SignatureVersion": "1.0",
		"SignName":         cfg.SignName,
		"TemplateCode":     cfg.TemplateCode,
		"TemplateParam":    msg.Body,
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"Version":          "2017-05-25",
	}
	query := canonicalQuery(params)
	stringToSign := "GET&%2F&" + rfc3986Encode(query)
	mac := hmac.New(sha1.New, []byte(cfg.AccessKeySecret+"&"))
	mac.Write([]byte(stringToSign))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	endpoint := endpointBase + "/?Signature=" + rfc3986Encode(signature) + "&" + query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := p.hc.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBodyBytes))
		_ = resp.Body.Close()
	}()
	var out struct {
		Code      string `json:"Code"`
		Message   string `json:"Message"`
		BizId     string `json:"BizId"`
		RequestID string `json:"RequestId"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBodyBytes)).Decode(&out); err != nil {
		return "", fmt.Errorf("sms provider decode response (http %d): %w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("sms provider http %d: code=%s msg=%s", resp.StatusCode, out.Code, out.Message)
	}
	if out.Code != "OK" {
		return "", fmt.Errorf("sms provider: code=%s msg=%s", out.Code, out.Message)
	}
	return "sms:" + out.BizId, nil
}

// SmsSender 短信渠道统一发送策略，通过 SmsProviderRegistry 路由至具体服务商。
type SmsSender struct {
	prov      SmsLookup
	fallback  SmsConfig
	hc        *http.Client
	providers *SmsProviderRegistry
}

// NewSmsSender 使用静态配置创建短信发送策略，默认注册 aliyun 服务商。
func NewSmsSender(cfg SmsConfig) *SmsSender {
	if cfg.Endpoint == "" {
		cfg.Endpoint = defaultAliyunSMSEndpoint
	}
	hc := secretx.SafeHTTPClient(10 * time.Second)
	return &SmsSender{
		fallback:  cfg,
		hc:        hc,
		providers: NewSmsProviderRegistry(NewAliyunSmsProvider(hc)),
	}
}

// NewDynamicSmsSender 创建支持 DB 热加载与环境变量兜底的短信发送策略。
func NewDynamicSmsSender(prov SmsLookup, fallback SmsConfig) *SmsSender {
	s := NewSmsSender(fallback)
	s.prov = prov
	return s
}

// RegisterProvider 向内部服务商注册表追加自定义短信服务商策略。
func (s *SmsSender) RegisterProvider(name string, p SmsProvider) {
	s.providers.Register(name, p)
}

func (s *SmsSender) resolve(ctx context.Context) SmsConfig {
	cfg := s.fallback
	if s.prov != nil {
		if c, ok := s.prov.SMS(ctx); ok {
			if c.Endpoint == "" {
				c.Endpoint = defaultAliyunSMSEndpoint
			}
			return c
		}
	}
	return cfg
}

// Name 返回渠道名 sms。
func (s *SmsSender) Name() string { return "sms" }

// Send 发送短信；msg.Recipient 为手机号，msg.Body 为合法 JSON 模板参数。
func (s *SmsSender) Send(ctx context.Context, msg OutboundMessage) (string, error) {
	cfg := s.resolve(ctx)
	provName := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provName == "" {
		provName = "aliyun"
	}
	provider, ok := s.providers.Get(provName)
	if !ok {
		return "", fmt.Errorf("%w: unsupported sms provider %q", ErrChannelUnavailable, cfg.Provider)
	}
	if !cfg.configured() {
		return "", ErrChannelUnavailable
	}
	return provider.Send(ctx, cfg, msg)
}

// rfc3986Encode 执行阿里云 RPC 签名要求的规范 RFC3986 百分比编码。
func rfc3986Encode(s string) string {
	return strings.NewReplacer("+", "%20", "*", "%2A", "%7E", "~").Replace(url.QueryEscape(s))
}

func canonicalQuery(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, rfc3986Encode(k)+"="+rfc3986Encode(params[k]))
	}
	return strings.Join(parts, "&")
}
