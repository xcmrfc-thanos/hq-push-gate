// 内部权益回源客户端（VIP 缓存驱逐兜底）：GET /internal/v1/entitlement/{uid}。
// 冻结契约响应：{"code":0,"msg":"ok","data":{"plan_type":"vip1","expire_time":1790000000000}}。
// 经受 resilience.Breaker 保护，短超时 500ms；失败/熔断时由调用方优雅降级。
package repository

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hqpush/gate/packages/resilience"
)

const (
	// entitlementFetchTimeout 回源短超时（冻结契约：500ms）。
	entitlementFetchTimeout = 500 * time.Millisecond
	// entitlementMaxBody 防御性限制回源响应体大小（1 MiB）。
	entitlementMaxBody = 1 << 20
)

// EntitlementResult 回源查询到的权益结果（expire 已归一化为秒级 Unix 时间戳）。
type EntitlementResult struct {
	PlanType      string
	ExpireUnixSec int64
}

// EntitlementFetcher 权益回源接口（便于单测注入）。
type EntitlementFetcher interface {
	Fetch(ctx context.Context, uid string) (EntitlementResult, bool, error)
}

// EntitlementBreakerConfig 权益回源熔断器配置：500ms 短超时 + 连续失败熔断。
func EntitlementBreakerConfig() resilience.Config {
	return resilience.Config{
		MaxFailures: 5,
		OpenTimeout: 10 * time.Second,
		HalfOpenMax: 1,
		Timeout:     entitlementFetchTimeout,
	}
}

// NewEntitlementBreaker 创建带 500ms 短超时的权益回源熔断器（可注入共享 resilience 指标）。
func NewEntitlementBreaker(m *resilience.Metrics) *resilience.Breaker {
	return resilience.NewBreaker("ws_gateway_entitlement", EntitlementBreakerConfig(), m)
}

type entitlementResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data *struct {
		PlanType   string `json:"plan_type"`
		ExpireTime int64  `json:"expire_time"`
	} `json:"data"`
}

// HTTPEntitlementFetcher GET /internal/v1/entitlement/{uid} 实现。
type HTTPEntitlementFetcher struct {
	baseURL string
	token   string
	client  *http.Client
	breaker *resilience.Breaker
}

func NewHTTPEntitlementFetcher(baseURL, token string, breaker *resilience.Breaker) *HTTPEntitlementFetcher {
	if breaker == nil {
		breaker = NewEntitlementBreaker(nil)
	}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   entitlementFetchTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     30 * time.Second,
	}
	return &HTTPEntitlementFetcher{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: entitlementFetchTimeout, Transport: tr},
		breaker: breaker,
	}
}

// WithBreaker 注入熔断器（nil 保留当前）。
func (f *HTTPEntitlementFetcher) WithBreaker(b *resilience.Breaker) *HTTPEntitlementFetcher {
	if b != nil {
		f.breaker = b
	}
	return f
}

// Fetch 查询真实权益；返回 (result, found, err)。未配置/空套餐返回 found=false, err=nil；
// 网络错误/非 2xx/非 0 code 返回 err（由 Breaker 计入失败并触发熔断）。
func (f *HTTPEntitlementFetcher) Fetch(ctx context.Context, uid string) (EntitlementResult, bool, error) {
	if f == nil || f.baseURL == "" || f.token == "" {
		return EntitlementResult{}, false, nil
	}
	target := f.baseURL + "/internal/v1/entitlement/" + url.PathEscape(uid)
	var res EntitlementResult
	var found bool
	err := f.breaker.Do(ctx, func(cctx context.Context) error {
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, target, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Internal-Token", f.token)
		resp, err := f.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, entitlementMaxBody))
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("entitlement status %d", resp.StatusCode)
		}
		var payload entitlementResponse
		if err := json.Unmarshal(body, &payload); err != nil {
			return err
		}
		if payload.Code != 0 {
			return fmt.Errorf("entitlement code %d: %s", payload.Code, payload.Msg)
		}
		if payload.Data == nil || strings.TrimSpace(payload.Data.PlanType) == "" {
			res = EntitlementResult{}
			found = false
			return nil
		}
		res = EntitlementResult{
			PlanType:      strings.TrimSpace(payload.Data.PlanType),
			ExpireUnixSec: normalizeEntitlementExpire(payload.Data.ExpireTime),
		}
		found = true
		return nil
	})
	if err != nil {
		return EntitlementResult{}, false, err
	}
	return res, found, nil
}

// normalizeEntitlementExpire 将契约毫秒时间戳归一化为秒（兼容已是秒的值；<=0 表示无期限）。
func normalizeEntitlementExpire(v int64) int64 {
	if v <= 0 {
		return 0
	}
	if v >= 1_000_000_000_000 {
		return v / 1000
	}
	return v
}
