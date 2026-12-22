package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const notifyRequestTimeout = 5 * time.Second

// notifyClient 调用 notify 内部 API 完成账号注销后的跨服务数据清理。
type notifyClient struct {
	baseURL string
	token   string
	client  *http.Client
}

func newNotifyClient(baseURL, token string, client *http.Client) *notifyClient {
	if client == nil {
		client = &http.Client{Timeout: notifyRequestTimeout}
	}
	return &notifyClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  client,
	}
}

func (c *notifyClient) configured() bool {
	return c != nil && c.baseURL != "" && c.token != ""
}

// DeleteUserData 调用 notify DELETE /internal/v1/user-data/{userId}。
// 仅 2xx 视为成功；非 2xx 返回错误由调用方走既有指数退避/死信。
func (c *notifyClient) DeleteUserData(ctx context.Context, userID string) error {
	if c == nil || !c.configured() {
		return errors.New("notify user-data delete not configured: HQ_NOTIFY_URL and HQ_INTERNAL_TOKEN are required")
	}
	if strings.TrimSpace(userID) == "" {
		return errors.New("notify user-data delete: missing userId")
	}
	endpoint := c.baseURL + "/internal/v1/user-data/" + url.PathEscape(userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return fmt.Errorf("notify user-data delete: build request: %w", err)
	}
	req.Header.Set("X-Internal-Token", c.token)
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("notify user-data delete: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		msg := strings.TrimSpace(string(body))
		if msg != "" {
			return fmt.Errorf("notify user-data delete: status %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("notify user-data delete: status %d", resp.StatusCode)
	}
	return nil
}
