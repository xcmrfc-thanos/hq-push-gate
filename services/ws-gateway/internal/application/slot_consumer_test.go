package application

import (
	"context"
	"errors"
	"testing"

	"github.com/segmentio/kafka-go"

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
