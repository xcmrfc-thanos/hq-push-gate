package application

import (
	"context"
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
