package eastmoney

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSnapshotRecoversPrimaryAfterFallbackTimeout(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryOK := false
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		ok := primaryOK
		mu.Unlock()
		if r.URL.Host == hosts[0] && !ok {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))

	ctx := context.Background()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("fallback snapshot: %v", err)
	}
	if got := c.active.Load(); got != 1 {
		t.Fatalf("active=%d want 1", got)
	}
	if c.fallbackSince.Load() == 0 {
		t.Fatal("fallbackSince should be recorded")
	}

	mu.Lock()
	primaryOK = true
	seen = nil
	mu.Unlock()
	c.fallbackSince.Store(time.Now().Add(-fallbackProbeInterval - time.Minute).UnixNano())

	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("recovery snapshot: %v", err)
	}
	if got := c.active.Load(); got != 0 {
		t.Fatalf("active=%d want 0", got)
	}
	if c.fallbackSince.Load() != 0 {
		t.Fatalf("fallbackSince should be cleared, got %d", c.fallbackSince.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || seen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", seen)
	}
}

func TestSnapshotFailedPrimaryProbeResetsFallbackTimer(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryRequests := 0
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		if isPrimary {
			primaryRequests++
		}
		mu.Unlock()
		if isPrimary {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }

	ctx := context.Background()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("first snapshot: %v", err)
	}
	if primaryRequests != 1 || c.active.Load() != 1 {
		t.Fatalf("primaryRequests=%d active=%d want 1/1", primaryRequests, c.active.Load())
	}

	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("probe snapshot: %v", err)
	}
	if primaryRequests != 2 {
		t.Fatalf("primaryRequests=%d want 2", primaryRequests)
	}
	if got := time.Unix(0, c.fallbackSince.Load()); !got.Equal(now) {
		t.Fatalf("fallbackSince=%v want %v", got, now)
	}

	mu.Lock()
	seen = nil
	mu.Unlock()
	now = now.Add(10 * time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("follow-up snapshot: %v", err)
	}
	if primaryRequests != 2 {
		t.Fatalf("primaryRequests=%d want 2", primaryRequests)
	}
	mu.Lock()
	if len(seen) != 1 || seen[0] != hosts[1] {
		t.Fatalf("expected direct fallback only, got %v", seen)
	}
	seen = nil
	mu.Unlock()

	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("second probe snapshot: %v", err)
	}
	if primaryRequests != 3 {
		t.Fatalf("primaryRequests=%d want 3", primaryRequests)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 || seen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", seen)
	}
}

func TestSnapshotPrimaryProbeClientTimeoutResetsFallbackAndUsesBackup(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	primaryRequests := 0
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		if isPrimary {
			primaryRequests++
			n := primaryRequests
			mu.Unlock()
			if n == 1 {
				return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		mu.Unlock()
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }
	c.http.Timeout = 20 * time.Millisecond

	ctx := context.Background()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("initial fallback snapshot: %v", err)
	}
	now = now.Add(fallbackProbeInterval + time.Second)
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); err != nil {
		t.Fatalf("client timeout should fall back to backup, got err: %v", err)
	}
	mu.Lock()
	gotPrimary := primaryRequests
	gotSeen := append([]string(nil), seen...)
	mu.Unlock()
	if gotPrimary != 2 || c.active.Load() != 1 {
		t.Fatalf("primaryRequests=%d active=%d want 2/1", gotPrimary, c.active.Load())
	}
	if got := time.Unix(0, c.fallbackSince.Load()); !got.Equal(now) {
		t.Fatalf("fallbackSince=%v want %v", got, now)
	}
	if len(gotSeen) == 0 || gotSeen[0] != hosts[0] {
		t.Fatalf("expected primary probe first, got %v", gotSeen)
	}
}

func TestSnapshotCallerCancelDuringPrimaryProbeDoesNotResetFallback(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	now := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)
	c := newClientWith(rtFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		mu.Lock()
		seen = append(seen, r.URL.Host)
		isPrimary := r.URL.Host == hosts[0]
		mu.Unlock()
		if isPrimary {
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return respJSON(snapshotOK)
	}))
	c.now = func() time.Time { return now }

	if _, _, err := c.Snapshot(context.Background(), []string{"600000"}); err != nil {
		t.Fatalf("initial fallback snapshot: %v", err)
	}
	oldSince := c.fallbackSince.Load()

	mu.Lock()
	seen = nil
	mu.Unlock()
	now = now.Add(fallbackProbeInterval + time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := c.Snapshot(ctx, []string{"600000"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancel should return context.Canceled, got %v", err)
	}
	if got := c.fallbackSince.Load(); got != oldSince || c.active.Load() != 1 {
		t.Fatalf("caller cancel mutated fallback state: since=%d active=%d", got, c.active.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, h := range seen {
		if h == hosts[1] {
			t.Fatalf("caller cancel must not fall back to backup, seen %v", seen)
		}
	}
}
