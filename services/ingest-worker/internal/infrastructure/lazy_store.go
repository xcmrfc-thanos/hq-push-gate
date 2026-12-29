// Package infrastructure 提供 ingest-worker 基础设施适配器：泛型懒重连存储包装、ClickHouse 与 Doris 落库策略。
package infrastructure

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	defaultRetryInterval  = 2 * time.Second
	defaultConnectTimeout = 5 * time.Second
)

// LazyStore 泛型懒连接/重连存储管理器：冷启动依赖不可达时不阻断启动，
// 在后续刷写触发 Get 时按重试间隔自动重建连接，并统一实现 Ready 状态与优雅关闭。
type LazyStore[T io.Closer] struct {
	mu             sync.Mutex
	name           string
	dsn            string
	store          T
	connected      bool
	connecting     bool
	connectDone    chan struct{}
	ready          atomic.Bool
	log            *slog.Logger
	lastErr        time.Time
	retryInterval  time.Duration
	connectTimeout time.Duration
	connect        func(context.Context, string) (T, error)
}

// NewLazyStore 创建泛型懒连接存储并尝试执行一次初始连接（dsn 为空时视为禁用且就绪）。
func NewLazyStore[T io.Closer](
	ctx context.Context,
	name, dsn string,
	connect func(context.Context, string) (T, error),
	log *slog.Logger,
) *LazyStore[T] {
	h := &LazyStore[T]{
		name:           name,
		dsn:            dsn,
		connect:        connect,
		log:            log,
		retryInterval:  defaultRetryInterval,
		connectTimeout: defaultConnectTimeout,
	}
	if dsn == "" {
		h.ready.Store(true)
	} else {
		_, _ = h.Get(ctx)
	}
	return h
}

// WithRetryInterval 自定义连接失败后的重连冷却间隔。
func (h *LazyStore[T]) WithRetryInterval(d time.Duration) *LazyStore[T] {
	if d > 0 {
		h.mu.Lock()
		h.retryInterval = d
		h.mu.Unlock()
	}
	return h
}

// Get 返回已建立的底层存储；未连接且超出重连冷却期时自动尝试重连（连接建链在锁外执行）。
func (h *LazyStore[T]) Get(ctx context.Context) (T, bool) {
	var zero T
	for {
		h.mu.Lock()
		if h.connected {
			s := h.store
			h.mu.Unlock()
			return s, true
		}
		if h.dsn == "" || h.connect == nil {
			h.mu.Unlock()
			return zero, false
		}
		if h.connecting {
			waitCh := h.connectDone
			h.mu.Unlock()
			select {
			case <-ctx.Done():
				return zero, false
			case <-waitCh:
				continue
			}
		}
		interval := h.retryInterval
		if interval <= 0 {
			interval = defaultRetryInterval
		}
		if !h.lastErr.IsZero() && time.Since(h.lastErr) < interval {
			h.mu.Unlock()
			return zero, false
		}
		h.connecting = true
		done := make(chan struct{})
		h.connectDone = done
		dsn := h.dsn
		connectFn := h.connect
		timeout := h.connectTimeout
		if timeout <= 0 {
			timeout = defaultConnectTimeout
		}
		h.mu.Unlock()

		cctx, cancel := context.WithTimeout(ctx, timeout)
		store, err := connectFn(cctx, dsn)
		cancel()

		h.mu.Lock()
		h.connecting = false
		h.connectDone = nil
		if err != nil {
			h.lastErr = time.Now()
			h.mu.Unlock()
			close(done)
			if h.log != nil {
				h.log.Warn(h.name+" connect failed", "dsn", SanitizeDSN(dsn), "err", err)
			}
			return zero, false
		}
		h.lastErr = time.Time{}
		h.store = store
		h.connected = true
		h.ready.Store(true)
		h.mu.Unlock()
		close(done)
		if h.log != nil {
			h.log.Info(h.name + " connected")
		}
		return store, true
	}
}

// Enabled 返回是否配置了非空 DSN。
func (h *LazyStore[T]) Enabled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dsn != ""
}

// Ready 无锁返回存储是否就绪（已连接或未配置 DSN 视为就绪）。
func (h *LazyStore[T]) Ready() bool {
	return h.ready.Load()
}

// Close 关闭底层存储并重置就绪状态。
func (h *LazyStore[T]) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.connected {
		_ = h.store.Close()
		var zero T
		h.store = zero
		h.connected = false
		h.ready.Store(h.dsn == "")
	}
}

var sensitiveQueryKeys = map[string]struct{}{
	"password": {},
	"pass":     {},
	"pwd":      {},
	"username": {},
	"user":     {},
	"secret":   {},
	"token":    {},
}

// SanitizeDSN 脱敏 ClickHouse/Doris DSN 中的用户名、密码与敏感查询参数，避免日志泄露凭据。
func SanitizeDSN(dsn string) string {
	raw := strings.TrimSpace(dsn)
	if raw == "" {
		return ""
	}
	if strings.Contains(raw, "://") {
		if u, err := url.Parse(raw); err == nil {
			u.User = nil
			q := u.Query()
			for k := range q {
				if _, secret := sensitiveQueryKeys[strings.ToLower(k)]; secret {
					q.Del(k)
				}
			}
			u.RawQuery = q.Encode()
			return u.String()
		}
	}
	if cfg, err := mysql.ParseDSN(raw); err == nil && cfg.Addr != "" {
		netName := cfg.Net
		if netName == "" {
			netName = "tcp"
		}
		return fmt.Sprintf("%s(%s)/%s", netName, cfg.Addr, cfg.DBName)
	}
	if idx := strings.LastIndex(raw, "@"); idx >= 0 {
		raw = raw[idx+1:]
	}
	if qidx := strings.Index(raw, "?"); qidx >= 0 {
		raw = raw[:qidx]
	}
	if raw == "" {
		return "<redacted>"
	}
	return raw
}
