package infrastructure

import (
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

func TestIPRateLimiterEvictsWhenAtCapacity(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	l := NewIPRateLimiter(1, 1)
	l.maxEntries = 2
	l.now = func() time.Time { return now }

	_ = l.Allow("10.0.0.1")
	now = now.Add(time.Second)
	_ = l.Allow("10.0.0.2")
	now = now.Add(time.Second)
	_ = l.Allow("10.0.0.3")
	if len(l.buckets) > 2 {
		t.Fatalf("bucket count=%d exceeds maxEntries=2", len(l.buckets))
	}
}
