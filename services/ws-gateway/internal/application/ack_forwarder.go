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

// AckForwarder 将客户端 ACK 异步转发给 notify（POST /internal/alerts/ack），
// 失败按退避重试，最终丢弃由补拉兜底。请求体携带 {"delivery_id","user_id"} 防越权
// （契约见 docs/architecture/03-data-and-contracts.md）。
type AckForwarder struct {
	url    string
	token  string
	ch     chan ackItem
	client *http.Client
	exec   *resilience.Executor
	log    *slog.Logger
	acked  func()
	failed func()
}

// NewAckForwarder 创建异步 ACK 转发器，默认使用内置 ws_gateway_ack 熔断器。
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
	defaultBreaker := resilience.NewBreaker("ws_gateway_ack", resilience.DefaultConfig(), nil)
	return &AckForwarder{
		url:    notifyURL + "/internal/alerts/ack",
		token:  token,
		ch:     make(chan ackItem, ackQueueSize),
		client: &http.Client{Timeout: ackTimeout, Transport: tr},
		exec:   resilience.NewExecutor(0, defaultBreaker),
		log:    log,
	}
}

// WithMetrics 注入 ACK 转发成功与失败计数回调。
func (f *AckForwarder) WithMetrics(acked, failed func()) *AckForwarder {
	f.acked, f.failed = acked, failed
	return f
}

// WithBreaker 注入共享熔断器（nil 保留当前内置熔断器）。
func (f *AckForwarder) WithBreaker(b *resilience.Breaker) *AckForwarder {
	if b != nil {
		f.exec = resilience.NewExecutor(0, b)
	}
	return f
}

// AckAsync 非阻塞入队客户端 ACK；队列满时记为失败，由客户端重试或补拉兜底。
func (f *AckForwarder) AckAsync(deliveryID, userID string) {
	f.AckAsyncWithTrace(deliveryID, userID, "")
}

// AckAsyncWithTrace 带 trace_id 入队 ACK，转发时以 W3C traceparent 头透传链路上下文。
func (f *AckForwarder) AckAsyncWithTrace(deliveryID, userID, traceID string) {
	select {
	case f.ch <- ackItem{deliveryID: deliveryID, userID: userID, traceID: traceID}:
	default:
		if f.failed != nil {
			f.failed()
		}
	}
}

// Run 启动并发 worker 消费 ACK 队列，ctx 取消后在有界时间内排空残留队列。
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
			timer := time.NewTimer(time.Duration(attempt) * 500 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		var status int
		err := f.exec.DoSync(ctx, func(cctx context.Context) error {
			req, rerr := http.NewRequestWithContext(cctx, http.MethodPost, f.url, bytes.NewReader(body))
			if rerr != nil {
				return rerr
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Internal-Token", f.token)
			req.Header.Set(obs.TraceparentHeader, obs.TraceparentValue(traceID))
			resp, derr := f.client.Do(req)
			if derr != nil {
				return derr
			}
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
			break
		}
	}
	if f.failed != nil {
		f.failed()
	}
	if f.log != nil {
		f.log.Warn("ack forward dropped after retries", "delivery_id", it.deliveryID, "user_id", it.userID)
	}
}
