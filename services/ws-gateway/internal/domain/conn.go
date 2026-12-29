// Package domain 定义 ws-gateway 核心领域模型：连接订阅集合、帧限速、行情丢旧保新缓冲与套餐权益（纯逻辑，无外部 I/O）。
package domain

import (
	"sync"
	"time"

	"github.com/hqpush/gate/packages/contract/wsproto"
)

// Subs 单连接订阅集合，强制执行冻结上限（单连接最多 200 个 symbol，见 docs/architecture/03-data-and-contracts.md）。
type Subs struct {
	mu  sync.RWMutex
	max int
	set map[string]struct{}
}

// NewSubs 创建上限为 max 的单连接订阅集合。
func NewSubs(max int) *Subs { return &Subs{max: max, set: make(map[string]struct{})} }

// Add 登记一个或多个 symbol；返回 false 表示达到上限。
func (s *Subs) Add(symKeys ...string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range symKeys {
		if _, ok := s.set[k]; !ok {
			if len(s.set) >= s.max {
				return false
			}
			s.set[k] = struct{}{}
		}
	}
	return true
}

// List 返回当前订阅集合快照（供心跳续期索引使用）。
func (s *Subs) List() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.set))
	for k := range s.set {
		out = append(out, k)
	}
	return out
}

// Remove 从订阅集合中移除指定 symbol。
func (s *Subs) Remove(symKeys ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range symKeys {
		delete(s.set, k)
	}
}

// Has 判断指定 symbol 是否已订阅。
func (s *Subs) Has(symKey string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.set[symKey]
	return ok
}

// All 返回当前全部订阅 symbol 的副本。
func (s *Subs) All() []string {
	return s.List()
}

// Len 返回当前已订阅的 symbol 数量。
func (s *Subs) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.set)
}

// QuoteBuffer 行情丢旧保新缓冲：每个 symbol 只保留最新时间戳的一条行情，
// 发送周期到期后批量刷出（见 docs/architecture/03-data-and-contracts.md）。
type QuoteBuffer struct {
	mu   sync.Mutex
	data map[string]wsproto.QuotePush
}

// NewQuoteBuffer 创建空的行情丢旧保新缓冲。
func NewQuoteBuffer() *QuoteBuffer { return &QuoteBuffer{data: make(map[string]wsproto.QuotePush)} }

// Push 写入一条行情；若缓冲中已有不旧于该条的同 symbol 行情则忽略。
func (b *QuoteBuffer) Push(q wsproto.QuotePush) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, ok := b.data[q.Symbol]; ok && cur.TS >= q.TS {
		return
	}
	b.data[q.Symbol] = q
}

// Drain 取出全部待发送行情并清空缓冲（复用底层 map 减少周期性分配）。
func (b *QuoteBuffer) Drain() []wsproto.QuotePush {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]wsproto.QuotePush, 0, len(b.data))
	for _, q := range b.data {
		out = append(out, q)
	}
	clear(b.data)
	return out
}

// FrameLimiter 滑动窗口帧限速器（冻结契约：20 帧/s，见 docs/architecture/05-security-and-api.md）。
type FrameLimiter struct {
	mu    sync.Mutex
	rate  int
	stamp []time.Time
}

// NewFrameLimiter 创建每秒最多放行 rate 帧的限速器。
func NewFrameLimiter(rate int) *FrameLimiter { return &FrameLimiter{rate: rate} }

// Allow 记录当前帧时间并判断是否放行；超过 1s 窗口上限返回 false。
func (l *FrameLimiter) Allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	windowStart := now.Add(-time.Second)
	keep := l.stamp[:0]
	for _, t := range l.stamp {
		if t.After(windowStart) {
			keep = append(keep, t)
		}
	}
	l.stamp = keep
	if len(l.stamp) >= l.rate {
		return false
	}
	l.stamp = append(l.stamp, now)
	return true
}

// KlinePeriods 单连接的 K 线周期订阅集合（分钟字符串，如 "1"/"5"/"60"）。
type KlinePeriods struct {
	mu  sync.RWMutex
	set map[string]struct{}
}

// NewKlinePeriods 创建空的 K 线周期订阅集合。
func NewKlinePeriods() *KlinePeriods {
	return &KlinePeriods{set: make(map[string]struct{})}
}

// Add 注册周期；超过单连接 8 周期上限返回 false。
func (k *KlinePeriods) Add(periods ...string) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range periods {
		if _, ok := k.set[p]; !ok {
			if len(k.set) >= 8 {
				return false
			}
			k.set[p] = struct{}{}
		}
	}
	return true
}

// Has 判断是否已订阅指定 K 线周期。
func (k *KlinePeriods) Has(period string) bool {
	k.mu.RLock()
	defer k.mu.RUnlock()
	_, ok := k.set[period]
	return ok
}

// Remove 移除指定 K 线周期订阅。
func (k *KlinePeriods) Remove(periods ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range periods {
		delete(k.set, p)
	}
}

// Periods 返回当前已订阅 K 线周期列表快照（供复核器降级摘除使用）。
func (k *KlinePeriods) Periods() []string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]string, 0, len(k.set))
	for p := range k.set {
		out = append(out, p)
	}
	return out
}
