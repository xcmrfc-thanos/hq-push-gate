package application

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type w3cAckRequest struct {
	DeliveryID string `json:"delivery_id"`
	UserID     string `json:"user_id"`
}

func TestAckForwarderConcurrentWorkersCarryUserID(t *testing.T) {
	const n = 32
	started := make(chan string, n)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()

	var headerErrors atomic.Int32
	var bodiesMu sync.Mutex
	bodies := make(map[string]string, n)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/internal/alerts/ack" {
			http.Error(w, "bad route", http.StatusBadRequest)
			return
		}
		if r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Internal-Token") != "test-internal-token" {
			headerErrors.Add(1)
		}
		var req w3cAckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		bodiesMu.Lock()
		bodies[req.DeliveryID] = req.UserID
		bodiesMu.Unlock()
		started <- req.DeliveryID
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	var acked, failed atomic.Int64
	ackedCh := make(chan struct{}, n)
	fwd := NewAckForwarder(ts.URL, "test-internal-token", nil).WithMetrics(
		func() { acked.Add(1); ackedCh <- struct{}{} },
		func() { failed.Add(1) },
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		fwd.Run(ctx)
		close(done)
	}()

	for i := 0; i < n; i++ {
		fwd.AckAsync(fmt.Sprintf("d-%d", i), fmt.Sprintf("u-%d", i))
	}

	// 若退化为单 worker，第二个请求永远不会同时 in-flight。
	for inFlight := 0; inFlight < 2; inFlight++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("expected at least two concurrent ACK workers")
		}
	}
	releaseAll()

	for i := 0; i < n; i++ {
		select {
		case <-ackedCh:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d/%d ACKs completed", i, n)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("AckForwarder.Run did not stop after cancel")
	}

	if got := acked.Load(); got != n {
		t.Fatalf("acked=%d, want %d", got, n)
	}
	if got := failed.Load(); got != 0 {
		t.Fatalf("failed=%d, want 0", got)
	}
	if got := headerErrors.Load(); got != 0 {
		t.Fatalf("header/content-type errors=%d", got)
	}
	bodiesMu.Lock()
	defer bodiesMu.Unlock()
	if len(bodies) != n {
		t.Fatalf("server saw %d distinct deliveries, want %d", len(bodies), n)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("d-%d", i)
		if got := bodies[id]; got != fmt.Sprintf("u-%d", i) {
			t.Fatalf("delivery %s user_id=%q, want u-%d", id, got, i)
		}
	}
}

func TestAckForwarderDoesNotRetry4xx(t *testing.T) {
	var attempts atomic.Int32
	var lastBody w3cAckRequest
	var bodyMu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		var req w3cAckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		bodyMu.Lock()
		lastBody = req
		bodyMu.Unlock()
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer ts.Close()

	var acked, failed atomic.Int64
	failedCh := make(chan struct{}, 1)
	fwd := NewAckForwarder(ts.URL, "tok", nil).WithMetrics(
		func() { acked.Add(1) },
		func() { failed.Add(1); failedCh <- struct{}{} },
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		fwd.Run(ctx)
		close(done)
	}()
	fwd.AckAsync("d-4xx", "u-4xx")
	select {
	case <-failedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("4xx ACK did not report failure promptly")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}

	if got := attempts.Load(); got != 1 {
		t.Fatalf("4xx must not retry, attempts=%d want 1", got)
	}
	if got := acked.Load(); got != 0 {
		t.Fatalf("4xx must not count as acked, got %d", got)
	}
	if got := failed.Load(); got != 1 {
		t.Fatalf("4xx failure metric=%d want 1", got)
	}
	bodyMu.Lock()
	defer bodyMu.Unlock()
	if lastBody.DeliveryID != "d-4xx" || lastBody.UserID != "u-4xx" {
		t.Fatalf("4xx request body=%+v, want delivery_id/user_id preserved", lastBody)
	}
}

func TestAckForwarderRetries5xxThreeTimes(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()

	var acked, failed atomic.Int64
	failedCh := make(chan struct{}, 1)
	fwd := NewAckForwarder(ts.URL, "tok", nil).WithMetrics(
		func() { acked.Add(1) },
		func() { failed.Add(1); failedCh <- struct{}{} },
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		fwd.Run(ctx)
		close(done)
	}()
	fwd.AckAsync("d-5xx", "u-5xx")
	select {
	case <-failedCh:
	case <-time.After(6 * time.Second):
		t.Fatal("5xx ACK retries did not finish")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}

	if got := attempts.Load(); got != 3 {
		t.Fatalf("5xx retry attempts=%d, want 3", got)
	}
	if got := acked.Load(); got != 0 {
		t.Fatalf("5xx must not count as acked, got %d", got)
	}
	if got := failed.Load(); got != 1 {
		t.Fatalf("5xx failure metric=%d want 1", got)
	}
}

func TestAckForwarderQueueFullCountsFailure(t *testing.T) {
	var acked, failed atomic.Int64
	fwd := NewAckForwarder("http://127.0.0.1:1", "tok", nil).WithMetrics(
		func() { acked.Add(1) },
		func() { failed.Add(1) },
	)
	for i := 0; i < ackQueueSize; i++ {
		fwd.AckAsync(fmt.Sprintf("d-%d", i), "u")
	}
	if got := failed.Load(); got != 0 {
		t.Fatalf("queue unexpectedly overflowed before capacity: failed=%d", got)
	}
	fwd.AckAsync("d-overflow", "u")
	if got := failed.Load(); got != 1 {
		t.Fatalf("queue overflow failure metric=%d want 1", got)
	}
	if got := acked.Load(); got != 0 {
		t.Fatalf("queue overflow must not report acked, got %d", got)
	}
}

func TestAckForwarderPostInjectsTraceHeaders(t *testing.T) {
	traceID := "0123456789abcdef0123456789abcdef"
	gotHeaders := make(chan http.Header, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders <- r.Header.Clone()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	fwd := NewAckForwarder(ts.URL, "tok", nil)
	fwd.post(context.Background(), ackItem{deliveryID: "d-trace", userID: "u-trace", traceID: traceID})

	select {
	case h := <-gotHeaders:
		if got := h.Get("X-Trace-Id"); got != traceID {
			t.Fatalf("X-Trace-Id=%q, want %q", got, traceID)
		}
		tp := h.Get("traceparent")
		if !strings.HasPrefix(tp, "00-"+traceID+"-") || !strings.HasSuffix(tp, "-01") {
			t.Fatalf("traceparent=%q, want W3C traceparent for trace %s", tp, traceID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ack request not received")
	}
}
