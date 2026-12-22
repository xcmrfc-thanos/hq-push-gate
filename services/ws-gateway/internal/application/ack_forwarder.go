package application

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"
)

type ackItem struct {
	deliveryID string
	userID     string
}

// AckForwarder 将客户端 ACK 异步转发给 notify（/internal/alerts/ack），
// 失败退避重试，最终丢弃由补拉兜底（ACK 幂等，不阻塞推送路径）。
// 契约 K3：请求体携带 {"delivery_id","user_id"} 防 IDOR。
type AckForwarder struct {
	url    string
	token  string
	ch     chan ackItem
	client *http.Client
	log    *slog.Logger
	acked  func()
	failed func()
}

func NewAckForwarder(notifyURL, token string, log *slog.Logger) *AckForwarder {
	return &AckForwarder{
		url:    notifyURL + "/internal/alerts/ack",
		token:  token,
		ch:     make(chan ackItem, 4096),
		client: &http.Client{Timeout: 3 * time.Second},
		log:    log,
	}
}

func (f *AckForwarder) WithMetrics(acked, failed func()) *AckForwarder {
	f.acked, f.failed = acked, failed
	return f
}

// AckAsync 入队（非阻塞，队列满计入失败指标：客户端会重发 ACK/补拉幂等）。
func (f *AckForwarder) AckAsync(deliveryID, userID string) {
	select {
	case f.ch <- ackItem{deliveryID: deliveryID, userID: userID}:
	default:
		if f.failed != nil {
			f.failed()
		}
	}
}

// Run 阻塞处理直到 ctx 取消；取消后在有界时间内排空队列残留 ACK。
func (f *AckForwarder) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			f.drain()
			return
		case it := <-f.ch:
			f.post(ctx, it)
		}
	}
}

// drain 退出前排空队列（在途 ACK 不丢失），总预算 2s。
func (f *AckForwarder) drain() {
	dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for {
		select {
		case it := <-f.ch:
			f.post(dctx, it)
		case <-dctx.Done():
			return
		default:
			return
		}
	}
}

func (f *AckForwarder) post(ctx context.Context, it ackItem) {
	body, _ := json.Marshal(map[string]string{"delivery_id": it.deliveryID, "user_id": it.userID})
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.url, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Internal-Token", f.token)
		resp, err := f.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}
		// 读尽并关闭响应体以复用 TCP Keep-Alive 连接
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if f.acked != nil {
				f.acked()
			}
			return
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			break // 4xx 客户端错误不重试
		}
	}
	if f.failed != nil {
		f.failed()
	}
	f.log.Warn("ack forward dropped after retries", "delivery_id", it.deliveryID, "user_id", it.userID)
}
