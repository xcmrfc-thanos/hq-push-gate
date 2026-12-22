package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
)

const (
	ackWorkers   = 16
	ackQueueSize = 4096
	ackTimeout   = 3 * time.Second
)

type ackItem struct {
	deliveryID string
	userID     string
	traceID    string
}

// AckForwarder 将客户端 ACK 异步转发给 notify（/internal/alerts/ack），
// 失败退避重试，最终丢弃由补拉兜底（ACK 幂等，不阻塞推送路径）。
// 契约 K3：请求体携带 {"delivery_id","user_id"} 防 IDOR。
type AckForwarder struct {
	url     string
	token   string
	ch      chan ackItem
	client  *http.Client
	breaker *resilience.Breaker
	log     *slog.Logger
	acked   func()
	failed  func()
}

func NewAckForwarder(notifyURL, token string, log *slog.Logger) *AckForwarder {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   ackTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 32,
		IdleConnTimeout:     30 * time.Second,
	}
	return &AckForwarder{
		url:     notifyURL + "/internal/alerts/ack",
		token:   token,
		ch:      make(chan ackItem, ackQueueSize),
		client:  &http.Client{Timeout: ackTimeout, Transport: tr},
		breaker: resilience.NewBreaker("ws_gateway_ack", resilience.DefaultConfig(), nil),
		log:     log,
	}
}

func (f *AckForwarder) WithMetrics(acked, failed func()) *AckForwarder {
	f.acked, f.failed = acked, failed
	return f
}

// WithBreaker 注入共享熔断器（可选；nil 回落内置 ws_gateway_ack 熔断器）。
func (f *AckForwarder) WithBreaker(b *resilience.Breaker) *AckForwarder {
	if b != nil {
		f.breaker = b
	}
	return f
}

// AckAsync 入队（非阻塞，队列满计入失败指标：客户端会重发 ACK/补拉幂等）。
func (f *AckForwarder) AckAsync(deliveryID, userID string) {
	f.AckAsyncWithTrace(deliveryID, userID, "")
}

// AckAsyncWithTrace 带 trace_id 入队，转发时注入 X-Trace-Id / traceparent 保持链路贯穿。
func (f *AckForwarder) AckAsyncWithTrace(deliveryID, userID, traceID string) {
	select {
	case f.ch <- ackItem{deliveryID: deliveryID, userID: userID, traceID: traceID}:
	default:
		if f.failed != nil {
			f.failed()
		}
	}
}

// Run 启动 16 个并发 worker，阻塞直到 ctx 取消；取消后在有界时间内排空队列残留 ACK。
func (f *AckForwarder) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for i := 0; i < ackWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.worker(ctx)
		}()
	}
	<-ctx.Done()
	wg.Wait()
	f.drain()
}

func (f *AckForwarder) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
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
	traceID := it.traceID
	if traceID == "" {
		traceID = obs.TraceFromCtx(ctx)
	}
	if traceID == "" {
		traceID = obs.NewTraceID()
	}
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		var status int
		err := f.breaker.Do(ctx, func(cctx context.Context) error {
			req, rerr := http.NewRequestWithContext(cctx, http.MethodPost, f.url, bytes.NewReader(body))
			if rerr != nil {
				return rerr
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Internal-Token", f.token)
			req.Header.Set(obs.TraceHeader, traceID)
			req.Header.Set(obs.TraceparentHeader, obs.TraceparentValue(traceID))
			resp, derr := f.client.Do(req)
			if derr != nil {
				return derr
			}
			// 读尽并关闭响应体以复用 TCP Keep-Alive 连接
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			status = resp.StatusCode
			if status >= 500 {
				return fmt.Errorf("notify ack status %d", status)
			}
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, resilience.ErrOpen) {
				// 熔断打开：不放大重试，按失败计数后由补拉兜底
				break
			}
			continue
		}
		if status >= 200 && status < 300 {
			if f.acked != nil {
				f.acked()
			}
			return
		}
		if status >= 400 && status < 500 {
			break // 4xx 客户端错误不重试
		}
	}
	if f.failed != nil {
		f.failed()
	}
	if f.log != nil {
		f.log.Warn("ack forward dropped after retries", "delivery_id", it.deliveryID, "user_id", it.userID)
	}
}
