package infrastructure

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestIPRateLimiterEnforcesBurstAndRefillsPerIP(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	l := NewIPRateLimiter(2, 2)
	l.now = func() time.Time { return now }

	if !l.Allow("10.0.0.1") || !l.Allow("10.0.0.1") {
		t.Fatal("first 2 requests within burst should pass")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("3rd immediate request should be rate limited")
	}
	// 不同 IP 独立配额。
	if !l.Allow("10.0.0.2") {
		t.Fatal("independent IP should pass")
	}
	// 推进 500ms（2 RPS => 恢复 1 令牌）。
	now = now.Add(500 * time.Millisecond)
	if !l.Allow("10.0.0.1") {
		t.Fatal("refilled token should pass")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("next request after single refilled token should fail")
	}
}

func TestIPRateLimiterLRUEvictionUnderCap(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	l := NewIPRateLimiterWithOptions(1, 2, 3, 5*time.Minute)
	l.now = func() time.Time { return now }

	// 插入 A、B、C 填满容量 3（各消耗 1 令牌，剩 1 令牌）。
	if !l.Allow("10.0.0.1") {
		t.Fatal("A should pass")
	}
	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.2") {
		t.Fatal("B should pass")
	}
	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.3") {
		t.Fatal("C should pass")
	}

	// 再次访问 A（消耗其最后 1 令牌并提升至 MRU 头部），此时 B 成为最久未访问（LRU）。
	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.1") {
		t.Fatal("A 2nd request should pass")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("A 3rd request should be denied")
	}

	// 插入 D：必须淘汰最久未访问的 B，而非 A。
	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.4") {
		t.Fatal("D should pass")
	}
	if l.Len() != 3 || l.Evictions() != 1 {
		t.Fatalf("len=%d evictions=%d, want 3/1", l.Len(), l.Evictions())
	}
	// A 仍在表内且令牌已耗尽，应继续被限流。
	if l.Allow("10.0.0.1") {
		t.Fatal("hot IP A must remain tracked and rate limited after LRU eviction")
	}
	// B 已被淘汰，重新进入应获得满额 burst（2 次连续通过）。
	if !l.Allow("10.0.0.2") || !l.Allow("10.0.0.2") {
		t.Fatal("evicted IP B should receive fresh burst on re-entry")
	}
}

func TestIPRateLimiterTTLExpiryEvictsAndResetsBucket(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	l := NewIPRateLimiterWithOptions(0.01, 1, 10, time.Minute)
	l.now = func() time.Time { return now }

	if !l.Allow("10.0.0.1") {
		t.Fatal("initial request for IP1 should pass")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("IP1 burst exhausted should be denied")
	}
	now = now.Add(10 * time.Second)
	if !l.Allow("10.0.0.2") {
		t.Fatal("IP2 should pass")
	}

	// 推进时钟至 IP1 超过 1m idleTTL，但 IP2 仍未过期（距上次访问 55s）。
	now = now.Add(55 * time.Second)
	if purged := l.PurgeExpired(); purged != 1 {
		t.Fatalf("PurgeExpired=%d, want 1 (only IP1 expired)", purged)
	}
	if l.Len() != 1 {
		t.Fatalf("len=%d, want 1 after purging IP1", l.Len())
	}

	// 继续推进 10s，IP2 也超期；此时新 IP 写入应自动清掉过期尾部。
	now = now.Add(10 * time.Second)
	if !l.Allow("10.0.0.3") {
		t.Fatal("IP3 should pass")
	}
	if l.Len() != 1 {
		t.Fatalf("len=%d, want 1 (expired IP2 swept on insert)", l.Len())
	}

	// 若未提前 Purge，已超期的存量条目在再次访问时也应按 TTL 重置满额桶。
	now = now.Add(2 * time.Minute)
	if !l.Allow("10.0.0.3") {
		t.Fatal("expired existing IP3 should reset to full burst")
	}
}

func TestIPRateLimiterSpoofedFloodBoundedConcurrentRace(t *testing.T) {
	const maxCap = 64
	l := NewIPRateLimiterWithOptions(1, 3, maxCap, 50*time.Millisecond)

	var wg sync.WaitGroup
	// 8 个并发协程制造伪造随机 IP 洪泛。
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 300; i++ {
				ip := fmt.Sprintf("198.51.%d.%d", worker, i)
				_ = l.Allow(ip)
				if n := l.Len(); n > maxCap {
					t.Errorf("tracked IP count %d exceeded cap %d", n, maxCap)
				}
			}
		}(g)
	}

	// 同时对单一热 IP 施压，验证 429 限流在并发洪泛下依然生效。
	allowedHot := 0
	var hotMu sync.Mutex
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				if l.Allow("203.0.113.9") {
					hotMu.Lock()
					allowedHot++
					hotMu.Unlock()
				}
			}
		}()
	}

	wg.Wait()
	if l.Len() > maxCap {
		t.Fatalf("final tracked IP count %d exceeds cap %d", l.Len(), maxCap)
	}
	if l.Evictions() < 2000 {
		t.Fatalf("expected >=2000 evictions under spoofed flood, got %d", l.Evictions())
	}
	if allowedHot > 4 {
		t.Fatalf("hot IP bypassed rate limit: allowed=%d (burst=3)", allowedHot)
	}
}
