package infrastructure

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/resilience"
)

type vipRedisHook struct {
	mu       sync.Mutex
	get      map[string]string
	mget     map[string]string
	getErr   error
	setErr   error
	getCalls int
	setCalls int
	setKey   string
	setVal   string
	setArgs  []any
}

func newVipRedisHook() *vipRedisHook {
	return &vipRedisHook{get: map[string]string{}, mget: map[string]string{}}
}

func (h *vipRedisHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *vipRedisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch cmd.Name() {
		case "get":
			h.getCalls++
			if h.getErr != nil {
				cmd.SetErr(h.getErr)
				return h.getErr
			}
			key := fmt.Sprint(cmd.Args()[1])
			v, ok := h.get[key]
			if !ok || v == "" {
				if sc, ok := cmd.(*redis.StringCmd); ok {
					sc.SetErr(redis.Nil)
					return redis.Nil
				}
				cmd.SetErr(redis.Nil)
				return redis.Nil
			}
			cmd.(*redis.StringCmd).SetVal(v)
			return nil
		case "mget":
			vals := make([]any, 0, len(cmd.Args())-1)
			for _, arg := range cmd.Args()[1:] {
				key := fmt.Sprint(arg)
				if v, ok := h.mget[key]; ok && v != "" {
					vals = append(vals, v)
				} else {
					vals = append(vals, nil)
				}
			}
			cmd.(*redis.SliceCmd).SetVal(vals)
			return nil
		case "set":
			h.setCalls++
			if h.setErr != nil {
				cmd.SetErr(h.setErr)
				return h.setErr
			}
			h.setKey = fmt.Sprint(cmd.Args()[1])
			h.setVal = fmt.Sprint(cmd.Args()[2])
			h.setArgs = append([]any(nil), cmd.Args()...)
			h.get[h.setKey] = h.setVal
			cmd.(*redis.StatusCmd).SetVal("OK")
			return nil
		default:
			return next(ctx, cmd)
		}
	}
}

func (h *vipRedisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func newTestVipStore(t *testing.T, hook *vipRedisHook) *RedisUserVipStore {
	t.Helper()
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", MaxRetries: -1})
	rdb.AddHook(hook)
	t.Cleanup(func() { _ = rdb.Close() })
	return NewRedisUserVipStore(rdb)
}

func TestUserVipFallbackOnCacheMissBackfillsRedis(t *testing.T) {
	uid := "01900000-0000-7000-8000-000000000401"
	expireMs := time.Now().Add(time.Hour).UnixMilli()
	var calls atomic.Int32
	var gotPath, gotMethod, gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotPath, gotMethod, gotToken = r.URL.Path, r.Method, r.Header.Get("X-Internal-Token")
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"plan_type":"vip2","expire_time":%d}}`, expireMs)
	}))
	defer srv.Close()

	hook := newVipRedisHook()
	store := newTestVipStore(t, hook).WithEntitlementFallback(srv.URL, "internal-secret")
	pt, ok := store.PlanType(context.Background(), uid)
	if !ok || pt != "vip2" {
		t.Fatalf("PlanType fallback=(%q,%v), want (vip2,true)", pt, ok)
	}
	if calls.Load() != 1 || gotMethod != http.MethodGet || gotPath != "/internal/v1/entitlement/"+uid || gotToken != "internal-secret" {
		t.Fatalf("fallback request method=%s path=%s token=%q calls=%d", gotMethod, gotPath, gotToken, calls.Load())
	}
	if hook.setCalls != 1 || hook.setKey != UserVipPrefix+uid {
		t.Fatalf("redis backfill setCalls=%d key=%q", hook.setCalls, hook.setKey)
	}
	wantVal := fmt.Sprintf("vip2|%d", expireMs/1000)
	if hook.setVal != wantVal {
		t.Fatalf("redis backfill value=%q, want %q", hook.setVal, wantVal)
	}
	var ttlFound bool
	for _, a := range hook.setArgs {
		if n, ok := a.(int64); ok && (n == int64(24*time.Hour/time.Second) || n == int64(24*time.Hour/time.Millisecond)) {
			ttlFound = true
		}
	}
	if !ttlFound {
		t.Fatalf("redis backfill missing 24h TTL args=%v", hook.setArgs)
	}

	pt, ok = store.PlanType(context.Background(), uid)
	if !ok || pt != "vip2" {
		t.Fatalf("cached PlanType=(%q,%v), want (vip2,true)", pt, ok)
	}
	if calls.Load() != 1 {
		t.Fatalf("cache hit must not call entitlement HTTP again, calls=%d", calls.Load())
	}
}

func TestUserVipFallbackDisabledWhenUnconfigured(t *testing.T) {
	uid := "01900000-0000-7000-8000-000000000402"
	hook := newVipRedisHook()
	store := newTestVipStore(t, hook).WithEntitlementFallback("", "tok").WithEntitlementFallback("http://127.0.0.1:1", "")
	if pt, ok := store.PlanType(context.Background(), uid); ok || pt != "" {
		t.Fatalf("disabled fallback PlanType=(%q,%v), want (\"\",false)", pt, ok)
	}
	if hook.setCalls != 0 {
		t.Fatalf("disabled fallback must not backfill redis, setCalls=%d", hook.setCalls)
	}
}

func TestUserVipFallbackGracefulOnBreakerOpen(t *testing.T) {
	uid := "01900000-0000-7000-8000-000000000403"
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	hook := newVipRedisHook()
	breaker := resilience.NewBreaker("ws_gateway_entitlement", resilience.Config{
		MaxFailures: 1, OpenTimeout: 10 * time.Second, HalfOpenMax: 1, Timeout: 500 * time.Millisecond,
	}, nil)
	store := newTestVipStore(t, hook).WithEntitlementBreaker(breaker).WithEntitlementFallback(srv.URL, "tok")

	if pt, ok := store.PlanType(context.Background(), uid); ok || pt != "" {
		t.Fatalf("first fallback failure PlanType=(%q,%v), want (\"\",false)", pt, ok)
	}
	if calls.Load() != 1 {
		t.Fatalf("first fallback calls=%d, want 1", calls.Load())
	}
	if breaker.State() != resilience.StateOpen {
		t.Fatalf("breaker state=%s, want open", breaker.State())
	}
	if pt, ok := store.PlanType(context.Background(), uid); ok || pt != "" {
		t.Fatalf("open breaker PlanType=(%q,%v), want (\"\",false)", pt, ok)
	}
	if calls.Load() != 1 {
		t.Fatalf("open breaker must short-circuit HTTP, calls=%d", calls.Load())
	}
}

func TestUserVipFallbackShortTimeout(t *testing.T) {
	uid := "01900000-0000-7000-8000-000000000404"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()

	hook := newVipRedisHook()
	store := newTestVipStore(t, hook).WithEntitlementFallback(srv.URL, "tok")
	start := time.Now()
	pt, ok := store.PlanType(context.Background(), uid)
	elapsed := time.Since(start)
	if ok || pt != "" {
		t.Fatalf("timeout fallback PlanType=(%q,%v), want (\"\",false)", pt, ok)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("fallback timeout too slow: %v (want ~500ms)", elapsed)
	}
	if elapsed < 300*time.Millisecond {
		t.Fatalf("fallback returned before 500ms timeout: %v", elapsed)
	}
}

func TestUserVipFallbackExpiredEntitlementTreatedAsFree(t *testing.T) {
	uid := "01900000-0000-7000-8000-000000000405"
	expireMs := time.Now().Add(-time.Hour).UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"code":0,"msg":"ok","data":{"plan_type":"vip3","expire_time":%d}}`, expireMs)
	}))
	defer srv.Close()

	hook := newVipRedisHook()
	store := newTestVipStore(t, hook).WithEntitlementFallback(srv.URL, "tok")
	pt, ok := store.PlanType(context.Background(), uid)
	if !ok || pt != "free" {
		t.Fatalf("expired fallback PlanType=(%q,%v), want (free,true)", pt, ok)
	}
	if hook.setVal != "free|0" {
		t.Fatalf("expired fallback backfill value=%q, want free|0", hook.setVal)
	}
}

func TestUserVipFallbackInBatchPlanTypesBoundedConcurrency(t *testing.T) {
	const total = 16
	uids := make([]string, total)
	for i := 0; i < total; i++ {
		uids[i] = fmt.Sprintf("u-batch-%02d", i)
	}
	var inFlight, maxInFlight atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
		inFlight.Add(-1)
		if !strings.Contains(r.URL.Path, "/internal/v1/entitlement/u-batch-") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"plan_type":"vip1","expire_time":0}}`))
	}))
	defer srv.Close()

	hook := newVipRedisHook()
	store := newTestVipStore(t, hook).WithEntitlementFallback(srv.URL, "tok")
	plans, err := store.PlanTypesBatch(context.Background(), uids)
	if err != nil {
		t.Fatalf("PlanTypesBatch err=%v", err)
	}
	if len(plans) != total {
		t.Fatalf("batch plans len=%d, want %d", len(plans), total)
	}
	for _, uid := range uids {
		if plans[uid] != "vip1" {
			t.Fatalf("plan[%s]=%q, want vip1", uid, plans[uid])
		}
	}
	peak := int(maxInFlight.Load())
	if peak < 2 || peak > entitlementFetchConcurrency {
		t.Fatalf("peak concurrency=%d, want within [2, %d]", peak, entitlementFetchConcurrency)
	}
}
