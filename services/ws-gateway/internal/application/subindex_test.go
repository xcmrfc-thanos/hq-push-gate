package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/resilience"
)

func TestSubIndexMarkConnWritesUserMappingWithTTL(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-1", 90*time.Second)

	uid := "01900000-0000-7000-8000-000000000001"
	if err := sub.MarkConn(context.Background(), uid); err != nil {
		t.Fatalf("MarkConn: %v", err)
	}
	key := contract.RedisConnPrefix + uid
	val, exp, ok := srv.kvValue(key)
	if !ok {
		t.Fatalf("expected %s to be written", key)
	}
	if val != "gw-1" {
		t.Fatalf("conn mapping value=%q want gw-1", val)
	}
	if exp.IsZero() {
		t.Fatalf("expected %s to carry PX TTL", key)
	}
	remaining := time.Until(exp)
	if remaining <= connKeyTTL-5*time.Second || remaining > connKeyTTL {
		t.Fatalf("conn TTL remaining=%v, want within (%v, %v]", remaining, connKeyTTL-5*time.Second, connKeyTTL)
	}
}

func TestSubIndexUnsubscribeOnlyWhenHubRefCountReachesZero(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-1", 90*time.Second)
	ctx := context.Background()
	hub := newTestHub()

	a := newDispatchConn("01900000-0000-7000-8000-000000000011")
	b := newDispatchConn("01900000-0000-7000-8000-000000000012")
	hub.Register(a)
	hub.Register(b)

	const sym = "m:600000"
	a.Subs.Add(sym)
	added := hub.LinkSym(a, sym)
	if len(added) != 1 || added[0] != sym {
		t.Fatalf("first connection should register symbol, got %v", added)
	}
	if err := sub.Subscribe(ctx, added...); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	if got := srv.setMembers(contract.RedisSymGwPrefix + sym); len(got) != 1 || got[0] != "gw-1" {
		t.Fatalf("symgw members after first subscribe=%v", got)
	}

	b.Subs.Add(sym)
	if added := hub.LinkSym(b, sym); len(added) != 0 {
		t.Fatalf("second connection must not be reported as newly added, got %v", added)
	}

	a.Subs.Remove(sym)
	if removed := hub.UnlinkSym(a, sym); len(removed) != 0 {
		t.Fatalf("refcount still 1, must not remove symbol, got %v", removed)
	}
	if got := srv.setMembers(contract.RedisSymGwPrefix + sym); len(got) != 1 || got[0] != "gw-1" {
		t.Fatalf("Redis subscription must stay while another conn holds it, got %v", got)
	}

	b.Subs.Remove(sym)
	removed := hub.UnlinkSym(b, sym)
	if len(removed) != 1 || removed[0] != sym {
		t.Fatalf("last unlink should report removed symbol, got %v", removed)
	}
	if err := sub.Unsubscribe(ctx, removed...); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	if got := srv.setMembers(contract.RedisSymGwPrefix + sym); len(got) != 0 {
		t.Fatalf("symgw members after last unsubscribe=%v, want empty", got)
	}
	if got := srv.setMembers(contract.RedisGwSubsPrefix + "gw-1"); len(got) != 0 {
		t.Fatalf("gwsubs members after last unsubscribe=%v, want empty", got)
	}
}

type pipelineHook struct {
	mu        sync.Mutex
	pipelines [][]string
}

func (h *pipelineHook) DialHook(next redis.DialHook) redis.DialHook          { return next }
func (h *pipelineHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }

func (h *pipelineHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		names := make([]string, len(cmds))
		for i, cmd := range cmds {
			names[i] = strings.ToLower(cmd.Name())
		}
		h.mu.Lock()
		h.pipelines = append(h.pipelines, names)
		h.mu.Unlock()
		return next(ctx, cmds)
	}
}

func TestSubIndexTouchBatchesEvery500Commands(t *testing.T) {
	if touchBatchSize != 500 {
		t.Fatalf("touchBatchSize=%d, want 500", touchBatchSize)
	}
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-2", 90*time.Second)
	ctx := context.Background()
	if err := sub.Subscribe(ctx, "m:warm"); err != nil {
		t.Fatalf("warm Subscribe: %v", err)
	}
	hook := &pipelineHook{}
	rdb.AddHook(hook)
	srv.mu.Lock()
	srv.keyExp[contract.RedisGwSubsPrefix+"gw-2"] = time.Now().Add(5 * time.Second)
	srv.mu.Unlock()

	userIDs := make([]string, 1201)
	for i := range userIDs {
		userIDs[i] = fmt.Sprintf("u%04d", i)
	}
	symKeys := make([]string, 501)
	for i := range symKeys {
		symKeys[i] = fmt.Sprintf("m:600%03d", i)
	}

	if err := sub.Touch(ctx, userIDs, symKeys); err != nil {
		t.Fatalf("Touch: %v", err)
	}

	hook.mu.Lock()
	pipelines := append([][]string(nil), hook.pipelines...)
	hook.mu.Unlock()
	if len(pipelines) != 5 {
		t.Fatalf("expected 5 pipeline batches, got %d", len(pipelines))
	}
	countCmd := func(names []string, want string) int {
		n := 0
		for _, name := range names {
			if name == want {
				n++
			}
		}
		return n
	}
	wantSets := []int{500, 500, 201}
	wantSymSadds := []int{500, 1}
	for i, want := range wantSets {
		if got := countCmd(pipelines[i], "set"); got != want {
			t.Fatalf("user batch %d set commands=%d, want %d", i, got, want)
		}
		if len(pipelines[i]) != want {
			t.Fatalf("user batch %d total commands=%d, want only %d SETs", i, len(pipelines[i]), want)
		}
	}
	for i, want := range wantSymSadds {
		if got := countCmd(pipelines[3+i], "sadd"); got != want+1 {
			t.Fatalf("symbol batch %d sadd commands=%d, want %d", i, got, want+1)
		}
		if got := countCmd(pipelines[3+i], "expire"); got != want+1 {
			t.Fatalf("symbol batch %d expire commands=%d, want %d", i, got, want+1)
		}
	}

	for _, uid := range userIDs {
		val, exp, ok := srv.kvValue(contract.RedisConnPrefix + uid)
		if !ok || val != "gw-2" || exp.IsZero() || time.Until(exp) <= 0 {
			t.Fatalf("conn key for %s invalid after Touch: val=%q ok=%v exp=%v", uid, val, ok, exp)
		}
	}
	for _, sym := range symKeys {
		found := false
		for _, m := range srv.setMembers(contract.RedisSymGwPrefix + sym) {
			if m == "gw-2" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("symgw key %s missing gateway gw-2", sym)
		}
	}
	srv.mu.Lock()
	exp, ok := srv.keyExp[contract.RedisGwSubsPrefix+"gw-2"]
	srv.mu.Unlock()
	if !ok || time.Until(exp) <= 60*time.Second {
		t.Fatalf("gwsubs TTL not refreshed after Touch, ok=%v remaining=%v", ok, time.Until(exp))
	}
}

func TestSubIndexTouchSelfHealsGwSubsAfterEviction(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-heal", 60*time.Second)
	ctx := context.Background()
	syms := []string{"m:600000", "m:000001", "m:300750"}
	if err := sub.Subscribe(ctx, syms...); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	srv.mu.Lock()
	delete(srv.sets, contract.RedisGwSubsPrefix+"gw-heal")
	delete(srv.keyExp, contract.RedisGwSubsPrefix+"gw-heal")
	srv.mu.Unlock()

	if err := sub.Touch(ctx, []string{"u1"}, syms); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	got := map[string]bool{}
	for _, m := range srv.setMembers(contract.RedisGwSubsPrefix + "gw-heal") {
		got[m] = true
	}
	for _, sym := range syms {
		if !got[sym] {
			t.Fatalf("Touch did not self-heal gwsubs member %q, got=%v", sym, got)
		}
	}
	srv.mu.Lock()
	exp, ok := srv.keyExp[contract.RedisGwSubsPrefix+"gw-heal"]
	srv.mu.Unlock()
	if !ok || time.Until(exp) < 50*time.Second {
		t.Fatalf("gwsubs TTL not refreshed after self-heal: ok=%v remaining=%v", ok, time.Until(exp))
	}
}

func TestSubIndexRemoveConnAtomicLuaOnlyDeletesOwnMapping(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-own", 90*time.Second)
	ctx := context.Background()

	uid := "01900000-0000-7000-8000-000000000077"
	if err := sub.MarkConn(ctx, uid); err != nil {
		t.Fatalf("MarkConn: %v", err)
	}
	if err := sub.RemoveConn(ctx, uid); err != nil {
		t.Fatalf("RemoveConn: %v", err)
	}
	if srv.hasKey(contract.RedisConnPrefix + uid) {
		t.Fatalf("own conn mapping %s must be removed", contract.RedisConnPrefix+uid)
	}
	if len(srv.scriptsSeen()) == 0 {
		t.Fatal("RemoveConn must use atomic Lua script")
	}

	other := "01900000-0000-7000-8000-000000000078"
	if err := rdb.Set(ctx, contract.RedisConnPrefix+other, "gw-other", time.Minute).Err(); err != nil {
		t.Fatalf("seed other mapping: %v", err)
	}
	if err := sub.RemoveConn(ctx, other); err != nil {
		t.Fatalf("RemoveConn other: %v", err)
	}
	if v, _, ok := srv.kvValue(contract.RedisConnPrefix + other); !ok || v != "gw-other" {
		t.Fatalf("other gateway mapping wrongly deleted/changed: v=%q ok=%v", v, ok)
	}
}

func TestSubIndexRemoveConnMissingIsNoop(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-own", 90*time.Second)
	if err := sub.RemoveConn(context.Background(), "no-such-user"); err != nil {
		t.Fatalf("RemoveConn missing key must be no-op: %v", err)
	}
}

func TestSubIndexUsesBreakerExecutor(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 50 * time.Millisecond})
	defer rdb.Close()
	breaker := resilience.NewBreaker("subindex_test", resilience.Config{
		MaxFailures: 1, OpenTimeout: 10 * time.Second, Timeout: 200 * time.Millisecond,
	}, nil)
	sub := NewSubIndex(rdb, "gw-b", 30*time.Second).WithBreaker(breaker)

	if err := sub.MarkConn(context.Background(), "u1"); err == nil {
		t.Fatal("expected dial error on first call")
	}
	if err := sub.MarkConn(context.Background(), "u1"); !errors.Is(err, resilience.ErrOpen) {
		t.Fatalf("expected ErrOpen when breaker tripped, got %v", err)
	}
}
