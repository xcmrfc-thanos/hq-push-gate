package infrastructure

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

type fakeCloser struct{ closed bool }

func (f *fakeCloser) Close() error {
	f.closed = true
	return nil
}

func TestLazyStoreReconnectAfterColdStartFailure(t *testing.T) {
	fake := &fakeCloser{}
	attempts := 0
	h := NewLazyStore(context.Background(), "doris", "user:pass@tcp(127.0.0.1:1)/doris",
		func(context.Context, string) (*fakeCloser, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("cold start unreachable")
			}
			return fake, nil
		}, slog.Default()).WithRetryInterval(10 * time.Millisecond)

	if h.Ready() {
		t.Fatal("store must not be ready after initial connect failure")
	}
	if _, ok := h.Get(context.Background()); ok {
		t.Fatal("retry within cooldown interval should stay throttled")
	}
	time.Sleep(15 * time.Millisecond)
	got, ok := h.Get(context.Background())
	if !ok || got != fake {
		t.Fatalf("Get()=(%v, %v), want connected store", got, ok)
	}
	if attempts != 2 || !h.Ready() {
		t.Fatalf("attempts=%d ready=%v want 2/true", attempts, h.Ready())
	}
	h.Close()
	if !fake.closed || h.Ready() {
		t.Fatal("Close must close underlying store and clear readiness")
	}
}

func TestLazyStoreEmptyDSNIsDisabledAndReady(t *testing.T) {
	h := NewLazyStore(context.Background(), "doris", "",
		func(context.Context, string) (*fakeCloser, error) {
			t.Fatal("connect must not be called for empty DSN")
			return nil, nil
		}, slog.Default())
	if h.Enabled() || !h.Ready() {
		t.Fatalf("Enabled=%v Ready=%v want false/true", h.Enabled(), h.Ready())
	}
	if _, ok := h.Get(context.Background()); ok {
		t.Fatal("empty DSN Get must return false")
	}
	h.Close()
}

func TestLazyStoreConnectRunsOutsideLockAndReadyIsLockFree(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	fake := &fakeCloser{}
	calls := 0
	h := NewLazyStore(context.Background(), "ck", "dsn://1",
		func(context.Context, string) (*fakeCloser, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("initial down")
			}
			close(started)
			<-release
			return fake, nil
		}, nil).WithRetryInterval(5 * time.Millisecond)
	time.Sleep(10 * time.Millisecond)

	resCh := make(chan bool, 2)
	go func() {
		_, ok := h.Get(context.Background())
		resCh <- ok
	}()
	<-started

	// 连接阻塞期间 Ready() 与 Enabled() 必须立即可用且不阻塞；并发 Get 等待同一次连接完成。
	if h.Ready() || !h.Enabled() {
		t.Fatalf("during connect: Ready=%v Enabled=%v want false/true", h.Ready(), h.Enabled())
	}
	go func() {
		_, ok := h.Get(context.Background())
		resCh <- ok
	}()
	close(release)
	if !<-resCh || !<-resCh {
		t.Fatal("both concurrent Get calls must succeed once connect finishes")
	}
	if calls != 2 || !h.Ready() {
		t.Fatalf("calls=%d ready=%v want 2/true", calls, h.Ready())
	}
}

func TestSanitizeDSNStripsCredentials(t *testing.T) {
	cases := []struct {
		name    string
		dsn     string
		wantSub string
		forbid  []string
	}{
		{
			name:    "clickhouse userinfo and query creds",
			dsn:     "clickhouse://admin:topsecret@127.0.0.1:23005/default?username=hqpush&password=p@ss&dial_timeout=5s",
			wantSub: "clickhouse://127.0.0.1:23005/default?dial_timeout=5s",
			forbid:  []string{"admin", "topsecret", "hqpush", "p@ss", "password", "username"},
		},
		{
			name:    "clickhouse query creds only",
			dsn:     "clickhouse://127.0.0.1:23005/default?username=hqpush&password=hqpush",
			wantSub: "clickhouse://127.0.0.1:23005/default",
			forbid:  []string{"hqpush", "password", "username"},
		},
		{
			name:    "doris mysql dsn",
			dsn:     "hqpush:s3cr3t@tcp(127.0.0.1:9030)/doris?timeout=5s",
			wantSub: "tcp(127.0.0.1:9030)/doris",
			forbid:  []string{"hqpush", "s3cr3t"},
		},
		{
			name:    "empty",
			dsn:     "",
			wantSub: "",
		},
	}
	for _, tc := range cases {
		got := SanitizeDSN(tc.dsn)
		if tc.wantSub == "" && got != "" {
			t.Fatalf("%s: got %q want empty", tc.name, got)
		}
		if tc.wantSub != "" && !strings.Contains(got, tc.wantSub) {
			t.Fatalf("%s: got %q want substring %q", tc.name, got, tc.wantSub)
		}
		for _, bad := range tc.forbid {
			if strings.Contains(got, bad) {
				t.Fatalf("%s: sanitized DSN %q leaked %q", tc.name, got, bad)
			}
		}
	}
}
