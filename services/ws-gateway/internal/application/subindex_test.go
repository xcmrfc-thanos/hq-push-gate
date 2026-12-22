package application

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

func TestSubIndexMarkConnWritesUserMappingWithTTL(t *testing.T) {
	srv := newW3CRedis(t)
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
	srv := newW3CRedis(t)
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

	// 第二个连接订阅同一 symbol：引用计数 1->2，不重复登记 Redis（added 为空）。
	b.Subs.Add(sym)
	if added := hub.LinkSym(b, sym); len(added) != 0 {
		t.Fatalf("second connection must not be reported as newly added, got %v", added)
	}

	// 第一个连接退订：引用计数 2->1，未归零 -> 不应取消 Redis 订阅。
	a.Subs.Remove(sym)
	if removed := hub.UnlinkSym(a, sym); len(removed) != 0 {
		t.Fatalf("refcount still 1, must not remove symbol, got %v", removed)
	}
	if got := srv.setMembers(contract.RedisSymGwPrefix + sym); len(got) != 1 || got[0] != "gw-1" {
		t.Fatalf("Redis subscription must stay while another conn holds it, got %v", got)
	}

	// 最后一个连接退订：引用计数归零 -> 才调用 Unsubscribe 清理 Redis 索引。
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

type w3cPipelineHook struct {
	mu        sync.Mutex
	pipelines [][]string
}

func (h *w3cPipelineHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *w3cPipelineHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook { return next }

func (h *w3cPipelineHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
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
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-2", 90*time.Second)
	ctx := context.Background()
	// 真实流程中 gwsubs 由建连/订阅创建；Touch 仅续期既有索引摘要。
	if err := sub.Subscribe(ctx, "m:warm"); err != nil {
		t.Fatalf("warm Subscribe: %v", err)
	}
	hook := &w3cPipelineHook{}
	rdb.AddHook(hook)
	// 将 gwsubs TTL 压短，验证 Touch 将其续期回配置 TTL。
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
	// 1201 userIDs -> 3 批（500/500/201）；501 symKeys -> 2 批（500/1）。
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
		// 每批 symbol 逐键 SADD symgw，外加 1 条批量 SADD 自愈写回 gwsubs。
		if got := countCmd(pipelines[3+i], "sadd"); got != want+1 {
			t.Fatalf("symbol batch %d sadd commands=%d, want %d (symgw per-key + gwsubs self-heal)", i, got, want+1)
		}
		if got := countCmd(pipelines[3+i], "expire"); got != want+1 {
			t.Fatalf("symbol batch %d expire commands=%d, want %d", i, got, want+1)
		}
	}

	for _, uid := range userIDs {
		val, exp, ok := srv.kvValue(contract.RedisConnPrefix + uid)
		if !ok {
			t.Fatalf("conn key for %s missing after Touch", uid)
		}
		if val != "gw-2" {
			t.Fatalf("conn key %s value=%q want gw-2", uid, val)
		}
		if exp.IsZero() || time.Until(exp) <= 0 {
			t.Fatalf("conn key %s TTL not refreshed", uid)
		}
	}
	for _, sym := range symKeys {
		members := srv.setMembers(contract.RedisSymGwPrefix + sym)
		found := false
		for _, m := range members {
			if m == "gw-2" {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("symgw key %s missing gateway gw-2: %v", sym, members)
		}
	}
	srv.mu.Lock()
	exp, ok := srv.keyExp[contract.RedisGwSubsPrefix+"gw-2"]
	srv.mu.Unlock()
	if !ok || time.Until(exp) <= 60*time.Second {
		t.Fatalf("gwsubs TTL not refreshed after Touch, ok=%v exp=%v remaining=%v", ok, exp, time.Until(exp))
	}
}

func TestSubIndexTouchSelfHealsGwSubsAfterEviction(t *testing.T) {
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-heal", 60*time.Second)
	ctx := context.Background()
	syms := []string{"m:600000", "m:000001", "m:300750"}
	if err := sub.Subscribe(ctx, syms...); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	// 模拟 gwsubs 集合被 Redis 驱逐/过期：删除键后仅剩 symgw。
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

func TestSubIndexRemoveConnOnlyDeletesOwnMapping(t *testing.T) {
	srv := newW3CRedis(t)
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

	// 映射已指向另一个 gateway 时不得误删。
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
	srv := newW3CRedis(t)
	rdb := srv.client(t)
	sub := NewSubIndex(rdb, "gw-own", 90*time.Second)
	if err := sub.RemoveConn(context.Background(), "no-such-user"); err != nil {
		t.Fatalf("RemoveConn missing key must be no-op: %v", err)
	}
}
