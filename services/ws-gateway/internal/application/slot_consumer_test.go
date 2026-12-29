package application

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
)

func TestRuleFromEventID(t *testing.T) {
	u5 := "01900000-0000-7000-8000-000000000005"
	u123 := "01900000-0000-7000-8000-0000000000123"
	cases := []struct {
		in   string
		want string
	}{
		{"r" + u5 + "-v1-w100", u5},
		{"r" + u123 + "-v999-w1", u123},
		{"", ""},
		{"bad", ""},
		{"r-x", ""},
	}
	for _, c := range cases {
		if got := ruleFromEventID(c.in); got != c.want {
			t.Errorf("ruleFromEventID(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestSlotConsumerLeaseGuardRejectsStaleAndCaches(t *testing.T) {
	calls, stale := 0, 0
	c := &SlotConsumer{
		slot: 3, selfID: "gw-old", log: obs.NewLogger("test"),
		staleSkipped: func() { stale++ },
	}
	c.WithLeaseGuard(func(context.Context, uint32) bool {
		calls++
		return false
	})
	if c.handle(context.Background(), kafka.Message{}) {
		t.Fatal("租约失效时应丢弃消息")
	}
	if c.handle(context.Background(), kafka.Message{}) {
		t.Fatal("租约失效时缓存窗口内仍应丢弃消息")
	}
	if calls != 1 {
		t.Fatalf("1s 内应复用租约校验结果，got calls=%d", calls)
	}
	if stale != 2 {
		t.Fatalf("staleSkipped 应计 2 次，got %d", stale)
	}
}

type fakeOffsetStore struct {
	getOff     int64
	getOK      bool
	getErr     error
	getCalls   int
	fencedErr  error
	fenced     int
	lastOffset int64
	lastGW     string
	lastToken  int64
}

func (f *fakeOffsetStore) GetSlotOffset(context.Context, uint32) (int64, bool, error) {
	f.getCalls++
	return f.getOff, f.getOK, f.getErr
}

func (f *fakeOffsetStore) SetSlotOffset(context.Context, uint32, int64) error {
	return errors.New("unexpected unfenced SetSlotOffset call")
}

func (f *fakeOffsetStore) SetSlotOffsetFenced(_ context.Context, _ uint32, gw string, fencing int64, offset int64) error {
	f.fenced++
	if f.fencedErr != nil {
		return f.fencedErr
	}
	f.lastOffset, f.lastGW, f.lastToken = offset, gw, fencing
	return nil
}

func TestSlotConsumerCommitOffsetRequiresLease(t *testing.T) {
	store := &fakeOffsetStore{}
	c := &SlotConsumer{slot: 2, selfID: "gw-a", rdb: store, log: obs.NewLogger("test")}

	// fencing token 不存在（已失租）：不提交、不推进 lastCommitted
	c.WithFencingToken(func(uint32) (int64, bool) { return 0, false })
	if got := c.commitOffset(context.Background(), 100, -1); got != -1 {
		t.Fatalf("lost lease must not advance lastCommitted, got %d", got)
	}
	if store.fenced != 0 {
		t.Fatalf("lost lease must not call SetSlotOffsetFenced, calls=%d", store.fenced)
	}

	// fencing 校验失败（租约被继任者替换）：不推进 lastCommitted
	store.fencedErr = errors.New("lease mismatch")
	c.WithFencingToken(func(uint32) (int64, bool) { return 42, true })
	if got := c.commitOffset(context.Background(), 100, -1); got != -1 {
		t.Fatalf("fenced failure must not advance lastCommitted, got %d", got)
	}
	if store.fenced != 1 || store.lastOffset != 0 {
		t.Fatalf("unexpected fenced call on failure: %+v", store)
	}

	// 正常提交：仅成功后推进 lastCommitted
	store.fencedErr = nil
	if got := c.commitOffset(context.Background(), 100, -1); got != 100 {
		t.Fatalf("successful commit should advance lastCommitted, got %d", got)
	}
	if store.fenced != 2 || store.lastOffset != 100 || store.lastGW != "gw-a" || store.lastToken != 42 {
		t.Fatalf("unexpected fenced offset call: %+v", store)
	}
}

type fakeOffsetSetter struct {
	mu      sync.Mutex
	errs    []error
	calls   int
	offsets []int64
}

func (f *fakeOffsetSetter) SetOffset(off int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.offsets = append(f.offsets, off)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return err
	}
	return nil
}

func TestSlotConsumerApplyStartOffsetRetriesUntilSuccess(t *testing.T) {
	setter := &fakeOffsetSetter{errs: []error{errors.New("temporary 1"), errors.New("temporary 2")}}
	c := &SlotConsumer{slot: 1, log: obs.NewLogger("test")}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !c.applyStartOffset(ctx, setter, 12345) {
		t.Fatal("applyStartOffset should succeed after retries")
	}
	if setter.calls != 3 {
		t.Fatalf("SetOffset calls=%d, want 3", setter.calls)
	}
	for i, off := range setter.offsets {
		if off != 12345 {
			t.Fatalf("call %d offset=%d, want 12345", i, off)
		}
	}
}

func TestSlotConsumerApplyStartOffsetStopsOnContextCancel(t *testing.T) {
	setter := &fakeOffsetSetter{errs: []error{errors.New("e1"), errors.New("e2"), errors.New("e3"), errors.New("e4")}}
	c := &SlotConsumer{slot: 1, log: obs.NewLogger("test")}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	if c.applyStartOffset(ctx, setter, 77) {
		t.Fatal("applyStartOffset must fail when context canceled before SetOffset succeeds")
	}
	if time.Since(start) > time.Second {
		t.Fatalf("applyStartOffset took too long to honor cancellation: %v", time.Since(start))
	}
}

func TestSlotConsumerNilPayloadsDoNotPanic(t *testing.T) {
	c := &SlotConsumer{
		slot:   0,
		selfID: "gw-1",
		sink:   newTestHub(),
		log:    obs.NewLogger("test"),
	}
	cases := []*hqv1.WsPushMsg{
		{GatewayId: "gw-1", GatewaySlot: 0, Payload: &hqv1.WsPushMsg_Quotes{Quotes: nil}},
		{GatewayId: "gw-1", GatewaySlot: 0, Payload: &hqv1.WsPushMsg_Quotes{Quotes: &hqv1.QuoteBatch{Ticks: []*hqv1.Tick{nil}}}},
		{GatewayId: "gw-1", GatewaySlot: 0, Payload: &hqv1.WsPushMsg_Kline{Kline: nil}},
		{GatewayId: "gw-1", GatewaySlot: 0, Payload: &hqv1.WsPushMsg_Alert{Alert: nil}},
	}
	for i, msg := range cases {
		if c.dispatchMsg(context.Background(), kafka.Message{}, msg) {
			t.Fatalf("case %d: nil payload must return false", i)
		}
	}
}
