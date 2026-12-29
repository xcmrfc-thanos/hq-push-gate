// Package httpnotify 提供调用 notify 内部 HTTP 接口的跨服务数据清理适配器。
package httpnotify

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/hqpush/gate/packages/obs"
)

const defaultRequestTimeout = 5 * time.Second

// Client 调用 notify 内部 API 完成账号注销后的跨服务数据清理。
type Client struct {
	baseURL string
	token   string
	client  *http.Client
}

// NewClient 构造 notify 内部清理客户端；client 为 nil 时使用带 5s 超时的默认客户端。
func NewClient(baseURL, token string, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: defaultRequestTimeout}
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  client,
	}
}

// Configured 返回基址与内部令牌是否均已就绪。
func (c *Client) Configured() bool {
	return c != nil && c.baseURL != "" && c.token != ""
}

// DeleteUserData 调用 notify DELETE /internal/v1/users/{userID}/data，
// 并注入 W3C traceparent 请求头；仅 2xx 视为成功。
func (c *Client) DeleteUserData(ctx context.Context, userID string) error {
	if !c.Configured() {
		return errors.New("notify user-data delete not configured: HQ_NOTIFY_URL and HQ_INTERNAL_TOKEN are required")
	}
	if strings.TrimSpace(userID) == "" {
		return errors.New("notify user-data delete: missing user_id")
	}
	endpoint := c.baseURL + "/internal/v1/users/" + url.PathEscape(userID) + "/data"
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return fmt.Errorf("notify user-data delete: build request: %w", err)
	}
	req.Header.Set("X-Internal-Token", c.token)
	injectTraceparent(ctx, req.Header)
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("notify user-data delete: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			return fmt.Errorf("notify user-data delete: status %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("notify user-data delete: status %d", resp.StatusCode)
	}
	return nil
}

func injectTraceparent(ctx context.Context, h http.Header) {
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(h))
	if h.Get(obs.TraceparentHeader) != "" {
		return
	}
	if id := obs.TraceFromCtx(ctx); id != "" {
		h.Set(obs.TraceparentHeader, obs.TraceparentValue(id))
	}
}
