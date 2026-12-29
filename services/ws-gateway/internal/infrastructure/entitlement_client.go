package infrastructure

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
	entitlementFetchTimeout = 500 * time.Millisecond
	entitlementMaxBody      = 1 << 20
)

// EntitlementResult 内部权益回源结果（ExpireUnixSec 为归一化后的秒级 Unix 时间戳，0 表示无期限）。
type EntitlementResult struct {
	PlanType      string
	ExpireUnixSec int64
}

// EntitlementFetcher 内部权益回源接口（GET /internal/v1/entitlement/{uid}）。
type EntitlementFetcher interface {
	Fetch(ctx context.Context, uid string) (EntitlementResult, bool, error)
}

// EntitlementBreakerConfig 返回内部权益回源熔断器默认配置（500ms 短超时 + 连续失败熔断）。
func EntitlementBreakerConfig() resilience.Config {
	return resilience.Config{
		MaxFailures: 5,
		OpenTimeout: 10 * time.Second,
		HalfOpenMax: 1,
		Timeout:     entitlementFetchTimeout,
	}
}

// NewEntitlementBreaker 创建带 500ms 短超时的权益回源熔断器。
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

// HTTPEntitlementFetcher 内部权益 HTTP 回源客户端（GET /internal/v1/entitlement/{uid}，
// 契约见 docs/architecture/03-data-and-contracts.md，expire_time 为毫秒时间戳）。
type HTTPEntitlementFetcher struct {
	baseURL string
	token   string
	client  *http.Client
	exec    *resilience.Executor
}

// NewHTTPEntitlementFetcher 创建权益回源客户端；breaker 为 nil 时创建默认 500ms 熔断器。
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
		exec:    resilience.NewExecutor(0, breaker),
	}
}

// WithBreaker 注入自定义熔断器（nil 保留当前熔断器）。
func (f *HTTPEntitlementFetcher) WithBreaker(b *resilience.Breaker) *HTTPEntitlementFetcher {
	if b != nil {
		f.exec = resilience.NewExecutor(0, b)
	}
	return f
}

// Fetch 回源查询用户真实权益；未配置或响应无套餐返回 (zero, false, nil)，网络/协议异常返回错误并计入熔断。
func (f *HTTPEntitlementFetcher) Fetch(ctx context.Context, uid string) (EntitlementResult, bool, error) {
	if f == nil || f.baseURL == "" || f.token == "" {
		return EntitlementResult{}, false, nil
	}
	target := f.baseURL + "/internal/v1/entitlement/" + url.PathEscape(uid)
	var res EntitlementResult
	var found bool
	err := f.exec.DoSync(ctx, func(cctx context.Context) error {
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
			ExpireUnixSec: expireMsToSec(payload.Data.ExpireTime),
		}
		found = true
		return nil
	})
	if err != nil {
		return EntitlementResult{}, false, err
	}
	return res, found, nil
}

// expireMsToSec 将契约毫秒时间戳转换为秒级时间戳；<=0 表示无期限。
func expireMsToSec(ms int64) int64 {
	if ms <= 0 {
		return 0
	}
	return ms / 1000
}
