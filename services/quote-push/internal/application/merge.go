// Package application 编排 quote-push 核心用例：行情合并、路由扇出以及 tick/K 线消费流水线。
package application

import (
	"sync"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/services/quote-push/internal/domain"
)

// Item 表示合并窗口中的一条行情记录及其关联的链路追踪 ID（尽力传播，见 docs/ops/observability/observability.md）。
type Item struct {
	tick    *hqv1.Tick
	traceID string
}

// Tick 返回条目携带的 protobuf 行情快照。
func (it *Item) Tick() *hqv1.Tick { return it.tick }

// TraceID 返回条目关联的链路追踪 ID（可能为空）。
func (it *Item) TraceID() string { return it.traceID }

// Merger 在合并窗口内按标的保留最新一条 tick（丢旧保新，见 docs/architecture/04-capacity-and-perf.md）。
type Merger struct {
	mu     sync.Mutex
	latest map[string]*Item
}

// NewMerger 创建线程安全的行情合并缓冲器。
func NewMerger() *Merger {
	return &Merger{latest: make(map[string]*Item)}
}

// Add 加入一条行情快照并丢弃更旧的数据；返回 true 表示同标的发生了合并省流。
func (m *Merger) Add(t *hqv1.Tick, traceID string) bool {
	if t == nil || t.Symbol == "" {
		return false
	}
	key := domain.SymbolKey(t.Market, t.Symbol)
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.latest[key]; ok {
		if cur.tick.TimestampMs >= t.TimestampMs {
			return true
		}
		m.latest[key] = &Item{tick: t, traceID: traceID}
		return true
	}
	m.latest[key] = &Item{tick: t, traceID: traceID}
	return false
}

// Flush 取出并清空当前窗口内全部合并后的行情条目（复用底层 map 容量）。
func (m *Merger) Flush() []*Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.latest) == 0 {
		return nil
	}
	out := make([]*Item, 0, len(m.latest))
	for _, it := range m.latest {
		out = append(out, it)
	}
	clear(m.latest)
	return out
}

// Len 返回当前合并窗口内待刷标的数。
func (m *Merger) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.latest)
}
