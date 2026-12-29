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
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

type fakeKlineStore struct {
	writes      int
	batchCalls  int
	batchWrites int
}

func (f *fakeKlineStore) WriteKlineCur(context.Context, string, string, int, []byte) error {
	f.writes++
	return nil
}

func (f *fakeKlineStore) WriteKlineCurBatch(_ context.Context, items []domain.KlineCur) error {
	f.batchCalls++
	f.batchWrites += len(items)
	return nil
}

func TestKlinePipelineMicroBatchPublishesSingleBatchAndMarksOffsets(t *testing.T) {
	idx := &fakeIndex{
		symGWs: map[string][]string{
			"A_SHARE:600000": {"gw-a"},
			"A_SHARE:000001": {"gw-a"},
		},
		gwSlots: map[string][]uint32{"gw-a": {7}},
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	store := &fakeKlineStore{}
	m := obs.NewMetrics()
	pm := NewPushMetrics(m)
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_kline_kafka", resilience.DefaultConfig(), nil))
	pipe := NewKlinePipeline(nil, "g", router, store, pub, exec, pm, slog.Default())

	raw1, err := proto.Marshal(&hqv1.Kline{
		Market: hqv1.Market_A_SHARE, Symbol: "600000", PeriodMin: 1, BeginTsMs: 1700000000000, Close: 12.34,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := proto.Marshal(&hqv1.Kline{
		Market: hqv1.Market_A_SHARE, Symbol: "000001", PeriodMin: 1, BeginTsMs: 1700000000000, Close: 10.50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := pipe.HandleMessage(context.Background(), kafka.Message{Partition: 0, Offset: 10, Value: raw1}); err != nil {
		t.Fatalf("HandleMessage 1: %v", err)
	}
	if err := pipe.HandleMessage(context.Background(), kafka.Message{Partition: 0, Offset: 12, Value: raw2}); err != nil {
		t.Fatalf("HandleMessage 2: %v", err)
	}
	if pub.batchCalls != 0 {
		t.Fatalf("expected buffered before flush, got batchCalls=%d", pub.batchCalls)
	}
	pipe.Flush(context.Background())

	if store.batchCalls != 1 || store.batchWrites != 2 {
		t.Fatalf("batchCalls=%d batchWrites=%d want 1/2", store.batchCalls, store.batchWrites)
	}
	if pub.batchCalls != 1 || pub.singleCalls != 0 || len(pub.records) != 2 {
		t.Fatalf("batchCalls=%d singleCalls=%d records=%d want 1/0/2", pub.batchCalls, pub.singleCalls, len(pub.records))
	}
	if pub.records[0].Key != "7" {
		t.Fatalf("slot key=%q want 7", pub.records[0].Key)
	}
	offsets := pipe.pending.Take()
	if len(offsets) != 1 || offsets[0].Offset != 12 {
		t.Fatalf("pending offsets=%+v want p0=12", offsets)
	}
}
