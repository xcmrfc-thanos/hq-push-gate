package application

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

func TestLeaseScriptFencingMismatchRejectsRenewAndRelease(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()

	var acquires, loses int
	mgr := NewLeaseManager(rdb, "gw-a", []uint32{0}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.OnAcquire = func(context.Context, uint32) { acquires++ }
	mgr.OnLose = func(context.Context, uint32) { loses++ }

	mgr.tick(ctx)
	rec1, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0")
	if !ok {
		t.Fatal("slot lease not stored after acquire")
	}
	if rec1.GatewayID != "gw-a" || rec1.FencingToken <= 0 {
		t.Fatalf("unexpected lease record after acquire: %+v", rec1)
	}
	if got := mgr.Held(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("expected held slot [0], got %v", got)
	}
	if acquires != 1 || loses != 0 {
		t.Fatalf("callbacks after acquire: acquire=%d lose=%d", acquires, loses)
	}

	mgr.tick(ctx)
	if got := mgr.Held(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("matching fencing token should keep lease, held=%v", got)
	}
	if acquires != 1 || loses != 0 {
		t.Fatalf("renew callbacks changed: acquire=%d lose=%d", acquires, loses)
	}

	successor := rec1
	successor.FencingToken = rec1.FencingToken + 100
	srv.setLeaseRecord(t, contract.RedisSlotLeasePfx+"0", successor)
	mgr.tick(ctx)
	if got := mgr.Held(); len(got) != 0 {
		t.Fatalf("mismatched fencing token must drop held lease, got %v", got)
	}
	if loses != 1 {
		t.Fatalf("OnLose must fire once on fencing mismatch, got %d", loses)
	}
	stored, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0")
	if !ok {
		t.Fatal("mismatched renew must not delete successor lease record")
	}
	if stored.FencingToken != successor.FencingToken {
		t.Fatalf("mismatched renew overwrote successor record: %+v", stored)
	}

	rdb2 := srv.client(t)
	mgr2 := NewLeaseManager(rdb2, "gw-b", []uint32{1}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	loses2 := 0
	mgr2.OnLose = func(context.Context, uint32) { loses2++ }
	mgr2.tick(ctx)
	recB, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "1")
	if !ok || recB.GatewayID != "gw-b" {
		t.Fatalf("mgr2 acquire failed: %+v ok=%v", recB, ok)
	}
	staleMeta := recB
	staleMeta.FencingToken = recB.FencingToken + 9
	srv.setLeaseRecord(t, contract.RedisSlotLeasePfx+"1", staleMeta)
	mgr2.releaseAll(ctx)
	if !srv.hasKey(contract.RedisSlotLeasePfx + "1") {
		t.Fatal("release with mismatched fencing_token must not DEL lease key")
	}
	afterRelease, _ := srv.leaseRecord(contract.RedisSlotLeasePfx + "1")
	if afterRelease.FencingToken != staleMeta.FencingToken || afterRelease.GatewayID != "gw-b" {
		t.Fatalf("release mutated mismatched lease record: %+v", afterRelease)
	}
	if loses2 != 1 {
		t.Fatalf("mismatched release should surface OnLose, got %d", loses2)
	}

	scripts := srv.scriptsSeen()
	if len(scripts) < 2 {
		t.Fatalf("expected lease scripts executed, got %d", len(scripts))
	}
	sawRenew, sawRelease := false, false
	for _, src := range scripts {
		if strings.Contains(src, "PEXPIRE") && strings.Contains(src, "rec[\"fencing_token\"] == tonumber(ARGV[4])") {
			sawRenew = true
		}
		if strings.Contains(src, "DEL") && strings.Contains(src, "rec[\"fencing_token\"] == tonumber(ARGV[2])") {
			sawRelease = true
		}
	}
	if !sawRenew || !sawRelease {
		t.Fatalf("lease Lua scripts missing fencing_token guards: renew=%v release=%v", sawRenew, sawRelease)
	}
}

func TestLeaseScriptMatchingFencingRenewExtendsTTL(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()

	mgr := NewLeaseManager(rdb, "gw-a", []uint32{2}, 2*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.tick(ctx)
	rec, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "2")
	if !ok {
		t.Fatal("lease not acquired")
	}
	srv.mu.Lock()
	srv.keyExp[contract.RedisSlotLeasePfx+"2"] = time.Now().Add(150 * time.Millisecond)
	srv.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	mgr.tick(ctx)
	got, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "2")
	if !ok {
		t.Fatal("matching renew unexpectedly lost lease")
	}
	if got.FencingToken != rec.FencingToken || got.GatewayID != "gw-a" {
		t.Fatalf("matching renew changed record: %+v vs %+v", got, rec)
	}
	srv.mu.Lock()
	deadline := srv.keyExp[contract.RedisSlotLeasePfx+"2"]
	srv.mu.Unlock()
	if time.Until(deadline) < time.Second {
		t.Fatalf("matching renew did not extend TTL, remaining=%v", time.Until(deadline))
	}
	if held := mgr.Held(); len(held) != 1 || held[0] != 2 {
		t.Fatalf("matching renew must keep held slot, got %v", held)
	}
}

type failSAddOnceHook struct {
	mu     sync.Mutex
	failed bool
}

func (h *failSAddOnceHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *failSAddOnceHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "sadd" {
			h.mu.Lock()
			if !h.failed {
				h.failed = true
				h.mu.Unlock()
				err := errors.New("injected sadd failure")
				cmd.SetErr(err)
				return err
			}
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (h *failSAddOnceHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func TestLeaseRenewSelfHealsGwSlotsAfterInitialSAddFailureAndEviction(t *testing.T) {
	srv := newFakeRedis(t)
	rdb := srv.client(t)
	ctx := context.Background()
	setKey := contract.RedisGwSlotsPfx + "gw-heal"

	hook := &failSAddOnceHook{}
	rdb.AddHook(hook)
	mgr := NewLeaseManager(rdb, "gw-heal", []uint32{0}, 3*time.Second, 4, slog.New(slog.NewTextHandler(io.Discard, nil)))
	mgr.tick(ctx)
	if _, ok := srv.leaseRecord(contract.RedisSlotLeasePfx + "0"); !ok {
		t.Fatal("lease record should still be acquired despite gwidslots SAdd failure")
	}
	if got := srv.setMembers(setKey); len(got) != 0 {
		t.Fatalf("expected injected first SAdd failure to leave gwidslots empty, got %v", got)
	}

	mgr.tick(ctx)
	members := srv.setMembers(setKey)
	if len(members) != 1 || members[0] != "0" {
		t.Fatalf("renew did not self-heal gwidslots membership: %v", members)
	}

	srv.mu.Lock()
	delete(srv.sets, setKey)
	delete(srv.keyExp, setKey)
	srv.mu.Unlock()
	mgr.tick(ctx)
	members = srv.setMembers(setKey)
	if len(members) != 1 || members[0] != "0" {
		t.Fatalf("renew after eviction did not rebuild gwidslots membership: %v", members)
	}
	if held := mgr.Held(); len(held) != 1 || held[0] != 0 {
		t.Fatalf("held slot changed: %v", held)
	}
}
