// Package source 定义主动拉取型行情源策略接口与注册中心（规范见 docs/architecture/02-system-architecture.md）。
// 行情源将标准化 Tick 交由 Ingest 端口统一校验并发布至 tick_raw，与 HTTP 被动接入并存。
package source

import (
	"context"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// Ingest 定义行情接入端口，与 application.IngestService 对齐。
type Ingest interface {
	Ingest(ctx context.Context, ticks []*domain.Tick) (int, error)
}

// MarketSource 为 domain.MarketSource 的类型别名，保持基础设施层与领域层端口完全一致。
type MarketSource = domain.MarketSource

// Prober 为 domain.Prober 的类型别名，用于主备行情源恢复探活。
type Prober = domain.Prober

// Factory 定义行情源构造工厂，用于向 Registry 注册具体策略实现。
type Factory func(cfg config.Config, ingest Ingest, log *slog.Logger) MarketSource

// Registry 管理已注册的行情源策略，按名称动态构建实例。
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

// NewRegistry 创建空的行情源策略注册中心。
func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]Factory)}
}

// Register 注册名为 name 的行情源策略（名称统一按小写去空白归一化）。
func (r *Registry) Register(name string, factory Factory) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || factory == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.factories[key] = factory
}

// Build 根据名称构建对应的行情源实例；未注册或为 off 时返回 (nil, false)。
func (r *Registry) Build(name string, cfg config.Config, ingest Ingest, log *slog.Logger) (MarketSource, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" || key == "off" {
		return nil, false
	}
	r.mu.RLock()
	factory, ok := r.factories[key]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	src := factory(cfg, ingest, log)
	return src, src != nil
}

// Names 返回已注册行情源名称的有序列表。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.factories))
	for name := range r.factories {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// RunWithRestart 以指数退避重启策略运行行情源：下游瞬断导致 Run 报错时自动重启，
// 仅在 ctx 取消或 Run 返回 nil 时退出。
func RunWithRestart(ctx context.Context, src MarketSource, log *slog.Logger) {
	if src == nil {
		return
	}
	backoff := time.Second
	for {
		err := src.Run(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		if log != nil {
			log.Error("market source exited, restarting", "source", src.Name(), "err", err, "backoff", backoff)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}
