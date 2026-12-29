package infrastructure

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

type ticketMemHook struct {
	mu    sync.Mutex
	kv    map[string]string
	peeks int
	takes int
}

func (h *ticketMemHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *ticketMemHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		switch strings.ToLower(cmd.Name()) {
		case "get", "getdel":
			args := cmd.Args()
			if len(args) < 2 {
				return next(ctx, cmd)
			}
			key := fmt.Sprint(args[1])
			h.mu.Lock()
			v, ok := h.kv[key]
			if strings.EqualFold(cmd.Name(), "getdel") {
				h.takes++
				if ok {
					delete(h.kv, key)
				}
			} else {
				h.peeks++
			}
			h.mu.Unlock()
			sc, isString := cmd.(*redis.StringCmd)
			if !isString {
				return next(ctx, cmd)
			}
			if !ok {
				sc.SetErr(redis.Nil)
				return redis.Nil
			}
			sc.SetVal(v)
			return nil
		default:
			return next(ctx, cmd)
		}
	}
}

func (h *ticketMemHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestRedisTicketStorePeekDoesNotConsumeAndTakeIsSingleUse(t *testing.T) {
	hook := &ticketMemHook{kv: map[string]string{"open:ws:tk_abc": "01900000-0000-7000-8000-000000000042"}}
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", MaxRetries: -1})
	rdb.AddHook(hook)
	t.Cleanup(func() { _ = rdb.Close() })
	breaker := resilience.NewBreaker("ws_gateway_redis", resilience.Config{
		MaxFailures: 2, OpenTimeout: 10 * time.Second, Timeout: time.Second,
	}, nil)
	store := NewRedisTicketStore(rdb).WithBreaker(breaker)
	ctx := context.Background()

	for i := 0; i < 2; i++ {
		uid, ok := store.Peek(ctx, "tk_abc")
		if !ok || uid != "01900000-0000-7000-8000-000000000042" {
			t.Fatalf("Peek %d: uid=%q ok=%v", i, uid, ok)
		}
	}
	if hook.takes != 0 {
		t.Fatalf("Peek must not call GETDEL, takes=%d", hook.takes)
	}

	uid, ok := store.Take(ctx, "tk_abc")
	if !ok || uid != "01900000-0000-7000-8000-000000000042" {
		t.Fatalf("Take: uid=%q ok=%v", uid, ok)
	}
	if _, ok := store.Take(ctx, "tk_abc"); ok {
		t.Fatal("Take must consume ticket (second Take must fail)")
	}
	if _, ok := store.Peek(ctx, "tk_abc"); ok {
		t.Fatal("Peek after Take must miss")
	}
}
