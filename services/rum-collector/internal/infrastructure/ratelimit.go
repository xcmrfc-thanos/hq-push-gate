// Package infrastructure 提供 rum-collector 基础设施原语：有界容量 TTL/LRU 按 IP 令牌桶限流器。
package infrastructure

import (
	"container/list"
	"sync"
	"time"
)

const (
	defaultRateLimitRPS   = 30.0
	defaultRateLimitBurst = 60
	maxTrackedIPs         = 10000
	idleBucketTTL         = 5 * time.Minute
)

type ipEntry struct {
	ip       string
	tokens   float64
	lastSeen time.Time
}

// IPRateLimiter 线程安全的按客户端 IP 内存令牌桶限流器。
// 内部使用哈希表 + 双向链表实现 O(1) LRU 访问提升与有界容量/空闲 TTL 淘汰，
// 防止伪造随机 IP 洪泛导致内存无界增长（OOM）。
type IPRateLimiter struct {
	mu         sync.Mutex
	rps        float64
	burst      float64
	maxEntries int
	idleTTL    time.Duration
	now        func() time.Time
	buckets    map[string]*list.Element
	lru        *list.List // Front=最近活跃(MRU), Back=最久未活跃(LRU)
	evictions  uint64
}

// NewIPRateLimiter 创建使用默认容量上限（10000）与空闲 TTL（5m）的按 IP 限流器。
func NewIPRateLimiter(rps float64, burst int) *IPRateLimiter {
	return NewIPRateLimiterWithOptions(rps, burst, maxTrackedIPs, idleBucketTTL)
}

// NewIPRateLimiterWithOptions 创建自定义容量上限与空闲 TTL 的按 IP 限流器；
// 非正参数自动回退至安全默认值。
func NewIPRateLimiterWithOptions(rps float64, burst, maxEntries int, idleTTL time.Duration) *IPRateLimiter {
	if rps <= 0 {
		rps = defaultRateLimitRPS
	}
	if burst <= 0 {
		burst = defaultRateLimitBurst
	}
	if maxEntries <= 0 {
		maxEntries = maxTrackedIPs
	}
	if idleTTL <= 0 {
		idleTTL = idleBucketTTL
	}
	return &IPRateLimiter{
		rps:        rps,
		burst:      float64(burst),
		maxEntries: maxEntries,
		idleTTL:    idleTTL,
		now:        time.Now,
		buckets:    make(map[string]*list.Element),
		lru:        list.New(),
	}
}

// Allow 判断来自 ip 的本次请求是否允许通过并消耗 1 个令牌。
func (l *IPRateLimiter) Allow(ip string) bool {
	if ip == "" {
		ip = "unknown"
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	var entry *ipEntry
	if elem, ok := l.buckets[ip]; ok {
		entry = elem.Value.(*ipEntry)
		if now.Sub(entry.lastSeen) >= l.idleTTL {
			entry.tokens = l.burst
			entry.lastSeen = now
		} else if elapsed := now.Sub(entry.lastSeen).Seconds(); elapsed > 0 {
			entry.tokens = min(l.burst, entry.tokens+elapsed*l.rps)
			entry.lastSeen = now
		}
		l.lru.MoveToFront(elem)
	} else {
		l.evictExpiredLocked(now)
		for len(l.buckets) >= l.maxEntries {
			l.evictOldestLocked()
		}
		entry = &ipEntry{ip: ip, tokens: l.burst, lastSeen: now}
		l.buckets[ip] = l.lru.PushFront(entry)
	}

	if entry.tokens < 1 {
		return false
	}
	entry.tokens--
	return true
}

// Len 返回当前限流器中追踪的 IP 条目数（线程安全）。
func (l *IPRateLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Evictions 返回累计淘汰条目数（含 TTL 过期淘汰与 LRU 容量淘汰）。
func (l *IPRateLimiter) Evictions() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evictions
}

// PurgeExpired 主动清理链表尾部已超期的空闲条目，返回本次回收条目数。
func (l *IPRateLimiter) PurgeExpired() int {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evictExpiredLocked(now)
}

// evictExpiredLocked 从 LRU 尾部（最久未访问）均摊 O(1) 清理已超过 idleTTL 的条目。
func (l *IPRateLimiter) evictExpiredLocked(now time.Time) int {
	removed := 0
	for back := l.lru.Back(); back != nil; {
		entry := back.Value.(*ipEntry)
		if now.Sub(entry.lastSeen) < l.idleTTL {
			break
		}
		prev := back.Prev()
		l.lru.Remove(back)
		delete(l.buckets, entry.ip)
		l.evictions++
		removed++
		back = prev
	}
	return removed
}

func (l *IPRateLimiter) evictOldestLocked() {
	back := l.lru.Back()
	if back == nil {
		return
	}
	entry := back.Value.(*ipEntry)
	l.lru.Remove(back)
	delete(l.buckets, entry.ip)
	l.evictions++
}
