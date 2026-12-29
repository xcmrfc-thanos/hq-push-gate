// Package infrastructure 提供 rum-collector 基础设施原语：有界容量 TTL/SLRU 按 IP 令牌桶限流器。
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
	ip        string
	tokens    float64
	lastSeen  time.Time
	hits      uint32
	protected bool
}

// IPRateLimiter 线程安全的按客户端 IP 内存令牌桶限流器。
// 内部使用哈希表 + 两段式双向链表（probation 观察段 + protected 活跃/限流保护段）实现 O(1) 访问提升、
// 空闲 TTL 淘汰与有界容量淘汰：
//   - 单次新 IP 进入 probation 段；重复访问或已耗尽/被限流的 IP 晋升至 protected 段；
//   - 达到容量上限时先按 TTL 清理尾部过期条目，再优先淘汰 probation 段（单次伪造 IP），
//     防止伪造随机 IP 洪泛把活跃被限流 IP 挤出缓存从而绕过 429 限流，同时严格约束总条目数防 OOM。
type IPRateLimiter struct {
	mu         sync.Mutex
	rps        float64
	burst      float64
	maxEntries int
	idleTTL    time.Duration
	now        func() time.Time
	buckets    map[string]*list.Element
	probation  *list.List // 单次访问且仍有余量的 IP（Front=MRU, Back=LRU）
	protected  *list.List // 重复活跃或已触发限流的 IP（Front=MRU, Back=LRU）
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
		probation:  list.New(),
		protected:  list.New(),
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

	if elem, ok := l.buckets[ip]; ok {
		entry := elem.Value.(*ipEntry)
		if now.Sub(entry.lastSeen) >= l.idleTTL {
			entry.tokens = l.burst - 1
			entry.lastSeen = now
			entry.hits = 1
			l.moveToProbationLocked(elem, entry)
			return true
		}
		if elapsed := now.Sub(entry.lastSeen).Seconds(); elapsed > 0 {
			entry.tokens = min(l.burst, entry.tokens+elapsed*l.rps)
			entry.lastSeen = now
		}
		entry.hits++
		if entry.tokens < 1 {
			l.moveToProtectedLocked(elem, entry)
			return false
		}
		entry.tokens--
		if entry.tokens < 1 || entry.hits >= 2 {
			l.moveToProtectedLocked(elem, entry)
		} else {
			l.moveToProbationLocked(elem, entry)
		}
		return true
	}

	l.evictExpiredLocked(now)
	for len(l.buckets) >= l.maxEntries {
		l.evictOneLocked()
	}
	entry := &ipEntry{
		ip:       ip,
		tokens:   l.burst - 1,
		lastSeen: now,
		hits:     1,
	}
	l.buckets[ip] = l.probation.PushFront(entry)
	return true
}

// Len 返回当前限流器中追踪的 IP 条目数（线程安全）。
func (l *IPRateLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Evictions 返回累计淘汰条目数（含 TTL 过期淘汰与容量淘汰）。
func (l *IPRateLimiter) Evictions() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evictions
}

// PurgeExpired 主动清理两段链表尾部已超期的空闲条目，返回本次回收条目数。
func (l *IPRateLimiter) PurgeExpired() int {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.evictExpiredLocked(now)
}

func (l *IPRateLimiter) moveToProtectedLocked(elem *list.Element, entry *ipEntry) {
	if entry.protected {
		l.protected.MoveToFront(elem)
		return
	}
	l.probation.Remove(elem)
	entry.protected = true
	l.buckets[entry.ip] = l.protected.PushFront(entry)
}

func (l *IPRateLimiter) moveToProbationLocked(elem *list.Element, entry *ipEntry) {
	if !entry.protected {
		l.probation.MoveToFront(elem)
		return
	}
	l.protected.Remove(elem)
	entry.protected = false
	l.buckets[entry.ip] = l.probation.PushFront(entry)
}

// evictExpiredLocked 从两段链表尾部（最久未访问）均摊 O(1) 清理已超过 idleTTL 的条目。
func (l *IPRateLimiter) evictExpiredLocked(now time.Time) int {
	return l.evictExpiredListLocked(l.probation, now) + l.evictExpiredListLocked(l.protected, now)
}

func (l *IPRateLimiter) evictExpiredListLocked(lst *list.List, now time.Time) int {
	removed := 0
	for back := lst.Back(); back != nil; {
		entry := back.Value.(*ipEntry)
		if now.Sub(entry.lastSeen) < l.idleTTL {
			break
		}
		prev := back.Prev()
		lst.Remove(back)
		delete(l.buckets, entry.ip)
		l.evictions++
		removed++
		back = prev
	}
	return removed
}

// evictOneLocked 优先淘汰 probation 段尾部（单次伪造 IP）；仅当 probation 为空时才淘汰 protected 段最久条目。
func (l *IPRateLimiter) evictOneLocked() {
	if back := l.probation.Back(); back != nil {
		entry := back.Value.(*ipEntry)
		l.probation.Remove(back)
		delete(l.buckets, entry.ip)
		l.evictions++
		return
	}
	if back := l.protected.Back(); back != nil {
		entry := back.Value.(*ipEntry)
		l.protected.Remove(back)
		delete(l.buckets, entry.ip)
		l.evictions++
	}
}
