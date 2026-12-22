package repository

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

// scriptHook 拦截脚本执行：evalsha 返回 NOSCRIPT 触发回落 EVAL，EVAL 返回预设结果/错误，
// 避免测试依赖真实 Redis 实例。
type scriptHook struct {
	mu     sync.Mutex
	calls  int
	result int64
	err    error
}

func (h *scriptHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *scriptHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		switch cmd.Name() {
		case "evalsha":
			cmd.SetErr(redis.ErrNoScript)
			return redis.ErrNoScript
		case "eval":
			h.mu.Lock()
			h.calls++
			result, err := h.result, h.err
			h.mu.Unlock()
			if err != nil {
				cmd.SetErr(err)
				return err
			}
			c, ok := cmd.(*redis.Cmd)
			if !ok {
				return next(ctx, cmd)
			}
			c.SetVal(result)
			return nil
		default:
			return next(ctx, cmd)
		}
	}
}

func (h *scriptHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *scriptHook) callCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls
}

func newHookedOffsetStore(t *testing.T, hook *scriptHook, breaker *resilience.Breaker) *OffsetStore {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", MaxRetries: -1})
	rdb.AddHook(hook)
	t.Cleanup(func() { _ = rdb.Close() })
	return NewOffsetStore(rdb).WithBreaker(breaker)
}

func TestSetSlotOffsetFencedLeaseNotHeldDoesNotTripBreaker(t *testing.T) {
	hook := &scriptHook{result: 0}
	breaker := resilience.NewBreaker("ws_gateway_redis", resilience.Config{
		MaxFailures: 1, OpenTimeout: 10 * time.Second, Timeout: time.Second,
	}, nil)
	store := newHookedOffsetStore(t, hook, breaker)
	ctx := context.Background()

	for i := 0; i < 12; i++ {
		err := store.SetSlotOffsetFenced(ctx, 0, "gw-a", 7, int64(100+i))
		if !errors.Is(err, ErrLeaseNotHeld) {
			t.Fatalf("call %d: want ErrLeaseNotHeld, got %v", i, err)
		}
	}
	if hook.callCount() != 12 {
		t.Fatalf("script calls=%d, want 12", hook.callCount())
	}
	if breaker.State() != resilience.StateClosed || breaker.Failures() != 0 {
		t.Fatalf("lease loss must not trip breaker: state=%s failures=%d", breaker.State(), breaker.Failures())
	}
	// 熔断器仍闭合：后续真实调用不被 ErrOpen 拒绝。
	hook.mu.Lock()
	hook.result = 1
	hook.mu.Unlock()
	if err := store.SetSlotOffsetFenced(ctx, 0, "gw-a", 7, 999); err != nil {
		t.Fatalf("valid fenced commit after lease losses failed: %v", err)
	}
}

func TestSetSlotOffsetFencedRealRedisErrorStillTripsBreaker(t *testing.T) {
	hook := &scriptHook{err: errors.New("redis: connection reset by peer")}
	breaker := resilience.NewBreaker("ws_gateway_redis", resilience.Config{
		MaxFailures: 1, OpenTimeout: 10 * time.Second, Timeout: time.Second,
	}, nil)
	store := newHookedOffsetStore(t, hook, breaker)
	ctx := context.Background()

	err := store.SetSlotOffsetFenced(ctx, 0, "gw-a", 7, 100)
	if errors.Is(err, ErrLeaseNotHeld) || err == nil {
		t.Fatalf("want real redis error, got %v", err)
	}
	if breaker.State() != resilience.StateOpen {
		t.Fatalf("real redis error must trip breaker: state=%s", breaker.State())
	}
	// Open 后应快速拒绝，不再执行脚本。
	if err := store.SetSlotOffsetFenced(ctx, 0, "gw-a", 7, 101); !errors.Is(err, resilience.ErrOpen) {
		t.Fatalf("want ErrOpen after breaker tripped, got %v", err)
	}
	if hook.callCount() != 1 {
		t.Fatalf("script calls while open=%d, want 1", hook.callCount())
	}
}
