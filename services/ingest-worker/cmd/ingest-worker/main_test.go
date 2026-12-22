package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/hqpush/gate/services/ingest-worker/internal/repository"
)

func TestNextFetchBackoffCapsAtFiveSeconds(t *testing.T) {
	cur := fetchBackoffInitial
	if cur != 200*time.Millisecond {
		t.Fatalf("initial backoff = %v, want 200ms", cur)
	}
	want := []time.Duration{
		200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond,
		1600 * time.Millisecond, 3200 * time.Millisecond, 5 * time.Second, 5 * time.Second,
	}
	for i, w := range want {
		if cur != w {
			t.Fatalf("step %d backoff = %v, want %v", i, cur, w)
		}
		cur = nextFetchBackoff(cur)
	}
	if got := nextFetchBackoff(fetchBackoffMax); got != fetchBackoffMax {
		t.Fatalf("capped backoff = %v, want %v", got, fetchBackoffMax)
	}
}

func TestSleepCtxReturnsFalseOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepCtx(ctx, time.Second) {
		t.Fatal("sleepCtx must return false when context is canceled")
	}
}

func TestServeAdminHTTPFailureInvokesOnFail(t *testing.T) {
	srv := &http.Server{Addr: "127.0.0.1:-1", Handler: http.NotFoundHandler()}
	failed := make(chan struct{})
	go serveAdminHTTP(srv, srv.Addr, slog.Default(), func() { close(failed) })
	select {
	case <-failed:
	case <-time.After(2 * time.Second):
		t.Fatal("listen failure must trigger onFail callback (stop)")
	}
}

type fakeArchiver struct {
	inserts int
	closed  bool
}

func (f *fakeArchiver) InsertAlertEvents(context.Context, []repository.AlertEventRow) error {
	f.inserts++
	return nil
}

func (f *fakeArchiver) Close() error {
	f.closed = true
	return nil
}

func TestDorisHolderLazyReconnectAfterColdStartFailure(t *testing.T) {
	fake := &fakeArchiver{}
	attempts := 0
	h := &dorisHolder{
		dsn: "user:pass@tcp(127.0.0.1:1)/doris", log: slog.Default(),
		retryInterval: 10 * time.Millisecond,
		connect: func(context.Context, string) (alertArchiver, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("cold start unreachable")
			}
			return fake, nil
		},
	}
	ctx := context.Background()
	if got := h.Get(ctx); got != nil {
		t.Fatal("first connect failure should return nil")
	}
	if h.Ready() {
		t.Fatal("holder must not be ready before connect succeeds")
	}
	if got := h.Get(ctx); got != nil {
		t.Fatal("retry within interval should stay throttled")
	}
	time.Sleep(15 * time.Millisecond)
	if got := h.Get(ctx); got == nil {
		t.Fatal("holder should reconnect after retry interval")
	}
	if attempts != 2 {
		t.Fatalf("connect attempts = %d, want 2", attempts)
	}
	if !h.Ready() {
		t.Fatal("holder should be ready after reconnect")
	}
	h.Close()
	if !fake.closed || h.Ready() {
		t.Fatal("Close must close underlying store and clear readiness")
	}
}

func TestDorisHolderEmptyDSNReturnsNil(t *testing.T) {
	h := &dorisHolder{log: slog.Default()}
	if got := h.Get(context.Background()); got != nil {
		t.Fatal("empty DSN should return nil store")
	}
	if !h.Ready() {
		t.Fatal("empty DSN should be considered ready (archive disabled)")
	}
	h.Close()
}
