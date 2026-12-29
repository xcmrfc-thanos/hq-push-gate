package infrastructure

import (
	"fmt"
	"sync"
	"sync/atomic"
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
	if !l.Allow("10.0.0.2") {
		t.Fatal("independent IP should pass")
	}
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

	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.1") {
		t.Fatal("A 2nd request should pass")
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("A 3rd request should be denied")
	}

	now = now.Add(10 * time.Millisecond)
	if !l.Allow("10.0.0.4") {
		t.Fatal("D should pass")
	}
	if l.Len() != 3 || l.Evictions() != 1 {
		t.Fatalf("len=%d evictions=%d, want 3/1", l.Len(), l.Evictions())
	}
	if l.Allow("10.0.0.1") {
		t.Fatal("hot IP A must remain tracked and rate limited after LRU eviction")
	}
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

	now = now.Add(55 * time.Second)
	if purged := l.PurgeExpired(); purged != 1 {
		t.Fatalf("PurgeExpired=%d, want 1 (only IP1 expired)", purged)
	}
	if l.Len() != 1 {
		t.Fatalf("len=%d, want 1 after purging IP1", l.Len())
	}

	now = now.Add(10 * time.Second)
	if !l.Allow("10.0.0.3") {
		t.Fatal("IP3 should pass")
	}
	if l.Len() != 1 {
		t.Fatalf("len=%d, want 1 (expired IP2 swept on insert)", l.Len())
	}

	now = now.Add(2 * time.Minute)
	if !l.Allow("10.0.0.3") {
		t.Fatal("expired existing IP3 should reset to full burst")
	}
}

func TestIPRateLimiterThrottledIPSurvivesSpoofedFloodAndStaysBounded(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	const maxCap = 32
	l := NewIPRateLimiterWithOptions(0.01, 3, maxCap, 5*time.Minute)
	l.now = func() time.Time { return now }

	attacker := "203.0.113.99"
	for i := 0; i < 3; i++ {
		if !l.Allow(attacker) {
			t.Fatalf("attacker initial burst %d should pass", i)
		}
	}
	if l.Allow(attacker) {
		t.Fatal("attacker 4th request must be denied")
	}

	for i := 0; i < 5000; i++ {
		now = now.Add(time.Millisecond)
		_ = l.Allow(fmt.Sprintf("198.51.%d.%d", i/250, i%250))
		if n := l.Len(); n > maxCap {
			t.Fatalf("len=%d exceeds cap=%d", n, maxCap)
		}
	}

	if l.Allow(attacker) {
		t.Fatal("throttled attacker IP must NOT be evicted or reset by spoofed-IP flood")
	}

	for i := 0; i < maxCap*2; i++ {
		ip := fmt.Sprintf("192.0.2.%d", i)
		for j := 0; j < 4; j++ {
			_ = l.Allow(ip)
		}
		if n := l.Len(); n > maxCap {
			t.Fatalf("len=%d exceeds cap=%d under distributed throttling", n, maxCap)
		}
	}
}

func TestIPRateLimiterSpoofedFloodBoundedConcurrentRace(t *testing.T) {
	const maxCap = 64
	l := NewIPRateLimiterWithOptions(0.01, 3, maxCap, time.Minute)

	const hotIP = "203.0.113.9"
	for i := 0; i < 3; i++ {
		if !l.Allow(hotIP) {
			t.Fatalf("hot IP burst %d should pass", i)
		}
	}
	if l.Allow(hotIP) {
		t.Fatal("hot IP 4th request must be denied before flood")
	}

	var wg sync.WaitGroup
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

	var bypassedHot atomic.Int32
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				if l.Allow(hotIP) {
					bypassedHot.Add(1)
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
	if got := bypassedHot.Load(); got != 0 {
		t.Fatalf("hot throttled IP bypassed rate limit under spoofed flood: bypassed=%d, want 0", got)
	}
}
