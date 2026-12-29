package application

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
)

type fakeKlineStore struct{ writes int }

func (f *fakeKlineStore) WriteKlineCur(context.Context, string, string, int, []byte) error {
	f.writes++
	return nil
}

func TestKlinePipelineHandleMessagePublishesWithSlotLabel(t *testing.T) {
	idx := &fakeIndex{
		symGWs:  map[string][]string{"A_SHARE:600000": {"gw-a"}},
		gwSlots: map[string][]uint32{"gw-a": {7}},
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	store := &fakeKlineStore{}
	m := obs.NewMetrics()
	pm := NewPushMetrics(m)
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_kline_kafka", resilience.DefaultConfig(), nil))
	pipe := NewKlinePipeline(nil, "g", router, store, pub, exec, pm, slog.Default())

	raw, err := proto.Marshal(&hqv1.Kline{
		Market:    hqv1.Market_A_SHARE,
		Symbol:    "600000",
		PeriodMin: 1,
		BeginTsMs: 1700000000000,
		Close:     12.34,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pipe.HandleMessage(context.Background(), kafka.Message{Value: raw}); err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if store.writes != 1 || pub.singleCalls != 1 {
		t.Fatalf("writes=%d singleCalls=%d want 1/1", store.writes, pub.singleCalls)
	}
	if pub.records[0].Key != "7" {
		t.Fatalf("slot key=%q want 7", pub.records[0].Key)
	}
}
