package application

import (
	"context"
	"errors"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
)

type fakeIndex struct {
	symGWs  map[string][]string
	gwSlots map[string][]uint32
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
	again, _ := r.Resolve(context.Background(), []string{"A_SHARE:600000"})
	if again["A_SHARE:600000"][0].GatewaySlot != targets["A_SHARE:600000"][0].GatewaySlot {
		t.Fatal("same symbol should route stably")
	}

	batches := r.Fanout(ticks, targets)
	if len(batches) == 0 {
		t.Fatal("expect non-empty fanout")
	}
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
		gwSlots: map[string][]uint32{"ws-x": {}},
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

type errIndex struct {
	symGWs  map[string][]string
	gwSlots map[string][]uint32
	slotErr error
}

func (e *errIndex) GatewaysOfSymbols(_ context.Context, symKeys []string) (map[string][]string, error) {
	out := make(map[string][]string, len(symKeys))
	for _, k := range symKeys {
		out[k] = e.symGWs[k]
	}
	return out, nil
}

func (e *errIndex) GatewaySlots(_ context.Context, gw string) ([]uint32, error) {
	if e.slotErr != nil {
		return nil, e.slotErr
	}
	return e.gwSlots[gw], nil
}

func TestRouterResolvePropagatesGatewaySlotsError(t *testing.T) {
	wantErr := errors.New("redis gateway slots unavailable")
	idx := &errIndex{
		symGWs:  map[string][]string{"A_SHARE:600000": {"ws-a"}},
		slotErr: wantErr,
	}
	r := NewRouter(idx, time.Minute)
	targets, err := r.Resolve(context.Background(), []string{"A_SHARE:600000"})
	if err == nil || !errors.Is(err, wantErr) {
		t.Fatalf("expect wrapped/original error %v, got %v", wantErr, err)
	}
	if len(targets["A_SHARE:600000"]) != 0 {
		t.Fatalf("expect no targets for failed gateway, got %+v", targets)
	}
	idx.slotErr = nil
	idx.gwSlots = map[string][]uint32{"ws-a": {3}}
	targets, err = r.Resolve(context.Background(), []string{"A_SHARE:600000"})
	if err != nil {
		t.Fatalf("expect recovery after error cleared, got %v", err)
	}
	if len(targets["A_SHARE:600000"]) != 1 || targets["A_SHARE:600000"][0].GatewaySlot != 3 {
		t.Fatalf("expect resolved target slot 3, got %+v", targets["A_SHARE:600000"])
	}
}

type partialErrIndex struct {
	symGWs  map[string][]string
	gwSlots map[string][]uint32
	failGW  string
}

func (p *partialErrIndex) GatewaysOfSymbols(_ context.Context, symKeys []string) (map[string][]string, error) {
	out := make(map[string][]string, len(symKeys))
	for _, k := range symKeys {
		out[k] = p.symGWs[k]
	}
	return out, nil
}

func (p *partialErrIndex) GatewaySlots(_ context.Context, gw string) ([]uint32, error) {
	if gw == p.failGW {
		return nil, errors.New("redis timeout for " + gw)
	}
	return p.gwSlots[gw], nil
}

func TestRouterResolveReturnsPartialTargetsWithError(t *testing.T) {
	idx := &partialErrIndex{
		symGWs:  map[string][]string{"HK:00700": {"ws-a", "ws-b"}},
		gwSlots: map[string][]uint32{"ws-a": {1}},
		failGW:  "ws-b",
	}
	r := NewRouter(idx, time.Minute)
	targets, err := r.Resolve(context.Background(), []string{"HK:00700"})
	if err == nil {
		t.Fatal("expect error when one gateway slot query fails")
	}
	if len(targets["HK:00700"]) != 1 || targets["HK:00700"][0].GatewayID != "ws-a" {
		t.Fatalf("expect partial target ws-a, got %+v", targets["HK:00700"])
	}
}

type batchSlotIndex struct {
	fakeIndex
	batchCalls int
	lastGWs    []string
}

func (b *batchSlotIndex) GatewaySlotsBatch(_ context.Context, gatewayIDs []string) (map[string][]uint32, error) {
	b.batchCalls++
	b.lastGWs = append([]string(nil), gatewayIDs...)
	out := make(map[string][]uint32, len(gatewayIDs))
	for _, gw := range gatewayIDs {
		out[gw] = b.gwSlots[gw]
	}
	return out, nil
}

func TestRouterResolveBatchesUniqueUncachedGateways(t *testing.T) {
	idx := &batchSlotIndex{
		fakeIndex: fakeIndex{
			symGWs: map[string][]string{
				"A_SHARE:600000": {"ws-a", "ws-b"},
				"A_SHARE:000001": {"ws-a", "ws-c"},
			},
			gwSlots: map[string][]uint32{
				"ws-a": {1},
				"ws-b": {2},
				"ws-c": {3},
			},
		},
	}
	r := NewRouter(idx, time.Minute)
	targets, err := r.Resolve(context.Background(), []string{"A_SHARE:600000", "A_SHARE:000001"})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if idx.batchCalls != 1 || len(idx.lastGWs) != 3 {
		t.Fatalf("expected 1 batch call for 3 unique gateways, got calls=%d gws=%v", idx.batchCalls, idx.lastGWs)
	}
	if len(targets["A_SHARE:600000"]) != 2 || len(targets["A_SHARE:000001"]) != 2 {
		t.Fatalf("unexpected targets: %+v", targets)
	}
}
