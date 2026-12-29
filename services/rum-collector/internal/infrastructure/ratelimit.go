// Package infrastructure 提供 rum-collector 基础设施原语：内存级按 IP 令牌桶限流器。
package infrastructure

import (
	"sync"
	"time"
)

const (
	defaultRateLimitRPS   = 30.0
	defaultRateLimitBurst = 60
	maxTrackedIPs         = 10000
	idleBucketTTL         = 5 * time.Minute
)

type ipBucket struct {
	tokens   float64
	lastSeen time.Time
}

// IPRateLimiter 线程安全的按客户端 IP 内存令牌桶限流器，带容量上限与空闲条目回收防 OOM。
type IPRateLimiter struct {
	mu         sync.Mutex
	rps        float64
	burst      float64
	maxEntries int
	idleTTL    time.Duration
	now        func() time.Time
	buckets    map[string]*ipBucket
}

// NewIPRateLimiter 创建按 IP 令牌桶限流器；非正参数回退为默认限流阈值。
func NewIPRateLimiter(rps float64, burst int) *IPRateLimiter {
	if rps <= 0 {
		rps = defaultRateLimitRPS
	}
	if burst <= 0 {
		burst = defaultRateLimitBurst
	}
	return &IPRateLimiter{
		rps:        rps,
		burst:      float64(burst),
		maxEntries: maxTrackedIPs,
		idleTTL:    idleBucketTTL,
		now:        time.Now,
		buckets:    make(map[string]*ipBucket),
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

	b, ok := l.buckets[ip]
	if !ok {
		if len(l.buckets) >= l.maxEntries {
			l.evictLocked(now)
		}
		b = &ipBucket{tokens: l.burst, lastSeen: now}
		l.buckets[ip] = b
	} else if elapsed := now.Sub(b.lastSeen).Seconds(); elapsed > 0 {
		b.tokens += elapsed * l.rps
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.lastSeen = now
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (l *IPRateLimiter) evictLocked(now time.Time) {
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) >= l.idleTTL {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) < l.maxEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for k, b := range l.buckets {
		if oldestKey == "" || b.lastSeen.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastSeen
		}
	}
	if oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}
