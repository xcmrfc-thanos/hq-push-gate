package application

import (
	"context"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
)

type fakeIndex struct {
	symGWs  map[string][]string
	gwSlots map[string][]uint32
}

func (f *fakeIndex) SymbolGateways(_ context.Context, symKey string) ([]string, error) {
	return f.symGWs[symKey], nil
}

func (f *fakeIndex) GatewaysOfSymbols(_ context.Context, symKeys []string) (map[string][]string, error) {
	out := make(map[string][]string, len(symKeys))
	for _, k := range symKeys {
		out[k] = f.symGWs[k]
	}
	return out, nil
}

func (f *fakeIndex) GatewaySlots(_ context.Context, gw string) ([]uint32, error) {
	return f.gwSlots[gw], nil
}

func TestRouterFanoutScattersAcrossGatewaySlots(t *testing.T) {
	idx := &fakeIndex{
		symGWs: map[string][]string{
			"A_SHARE:600000": {"ws-b", "ws-a"},
			"A_SHARE:000001": {"ws-a"},
		},
		gwSlots: map[string][]uint32{
			"ws-a": {3, 1},
			"ws-b": {7},
		},
	}
	r := NewRouter(idx, time.Minute)
	ticks := []*hqv1.Tick{
		{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: 1},
		{Market: hqv1.Market_A_SHARE, Symbol: "000001", TimestampMs: 2},
	}
	targets, err := r.Resolve(context.Background(), []string{"A_SHARE:600000", "A_SHARE:000001"})
	if err != nil {
		t.Fatal(err)
	}

	// 每个 gateway 只投一个目标槽位，且槽位必须属于该 gateway 的租约集合
	for sym, list := range targets {
		for _, tgt := range list {
			allowed := map[uint32]bool{}
			for _, s := range idx.gwSlots[tgt.GatewayID] {
				allowed[s] = true
			}
			if !allowed[tgt.GatewaySlot] {
				t.Fatalf("%s targets %s with unleased slot %d", sym, tgt.GatewayID, tgt.GatewaySlot)
			}
		}
	}
	// 同一 symbol 稳定路由（缓存/重算一致）
	again, _ := r.Resolve(context.Background(), []string{"A_SHARE:600000"})
	if again["A_SHARE:600000"][0].GatewaySlot != targets["A_SHARE:600000"][0].GatewaySlot {
		t.Fatal("same symbol should route stably")
	}

	batches := r.Fanout(ticks, targets)
	if len(batches) == 0 {
		t.Fatal("expect non-empty fanout")
	}
	// ws-b 只有一个槽位 7
	for tgt := range batches {
		if tgt.GatewayID == "ws-b" && tgt.GatewaySlot != 7 {
			t.Fatalf("ws-b should use slot 7, got %d", tgt.GatewaySlot)
		}
		if tgt.GatewayID == "ws-a" && tgt.GatewaySlot != 1 && tgt.GatewaySlot != 3 {
			t.Fatalf("ws-a slot must be leased, got %d", tgt.GatewaySlot)
		}
	}
}

func TestRouterSkipsGatewayWithoutSlots(t *testing.T) {
	idx := &fakeIndex{
		symGWs:  map[string][]string{"HK:00700": {"ws-x"}},
		gwSlots: map[string][]uint32{"ws-x": {}}, // 未持有槽位（扩缩容中）
	}
	r := NewRouter(idx, time.Minute)
	targets, err := r.Resolve(context.Background(), []string{"HK:00700"})
	if err != nil {
		t.Fatal(err)
	}
	if len(targets["HK:00700"]) != 0 {
		t.Fatalf("should skip gateway without slots, got %+v", targets)
	}
}
