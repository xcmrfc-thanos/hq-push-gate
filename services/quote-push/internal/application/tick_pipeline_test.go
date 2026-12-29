package application

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
)

func TestOffsetPendingKeepsMaxOffsetPerPartition(t *testing.T) {
	p := &OffsetPending{}
	p.Mark(kafka.Message{Partition: 0, Offset: 10})
	p.Mark(kafka.Message{Partition: 1, Offset: 3})
	p.Mark(kafka.Message{Partition: 0, Offset: 7})
	p.Mark(kafka.Message{Partition: 1, Offset: 20})
	msgs := p.Take()
	if len(msgs) != 2 {
		t.Fatalf("expect 2 partition offsets, got %d: %+v", len(msgs), msgs)
	}
	got := map[int]int64{}
	for _, m := range msgs {
		got[m.Partition] = m.Offset
	}
	if got[0] != 10 || got[1] != 20 {
		t.Fatalf("expect p0=10 p1=20, got %+v", got)
	}
	if len(p.Take()) != 0 {
		t.Fatal("expect empty after Take")
	}
}

func TestOffsetPendingEmptyTake(t *testing.T) {
	p := &OffsetPending{}
	if msgs := p.Take(); len(msgs) != 0 {
		t.Fatalf("expect empty on empty pending, got %+v", msgs)
	}
}

type fakePublisher struct {
	singleCalls int
	batchCalls  int
	records     []kafkax.ProtoRecord
}

func (f *fakePublisher) PublishProto(_ context.Context, _ string, key string, msg proto.Message) error {
	f.singleCalls++
	f.records = append(f.records, kafkax.ProtoRecord{Key: key, Msg: msg})
	return nil
}

func (f *fakePublisher) PublishProtoBatch(_ context.Context, _ string, records []kafkax.ProtoRecord) error {
	f.batchCalls++
	f.records = append(f.records, records...)
	return nil
}

type fakeSnapshotStore struct{}

func (fakeSnapshotStore) WriteSnapshots(context.Context, []*hqv1.Tick) error { return nil }

func TestFlushPublishesSingleBatch(t *testing.T) {
	merger := NewMerger()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", LastPrice: 10, PreClose: 9, TimestampMs: 1}, "trace-a")
	merger.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", LastPrice: 300, PreClose: 290, TimestampMs: 2}, "trace-b")
	idx := &fakeIndex{
		symGWs: map[string][]string{
			"A_SHARE:600000": {"gw-a"},
			"HK:00700":       {"gw-b"},
		},
		gwSlots: map[string][]uint32{
			"gw-a": {1, 2},
			"gw-b": {7},
		},
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_quote_push_kafka", resilience.DefaultConfig(), nil))
	pm := NewPushMetrics(obs.NewMetrics())
	pipe := NewTickPipeline(nil, "g", time.Second, time.Second, merger, router, fakeSnapshotStore{}, pub, exec, pm, slog.Default())

	pipe.Flush(context.Background())

	if pub.batchCalls != 1 {
		t.Fatalf("expect single PublishProtoBatch call, got %d", pub.batchCalls)
	}
	if len(pub.records) != 2 {
		t.Fatalf("expect 2 batch records, got %d", len(pub.records))
	}
	for _, r := range pub.records {
		msg, ok := r.Msg.(*hqv1.WsPushMsg)
		if !ok || msg.Payload == nil {
			t.Fatalf("unexpected record %+v", r)
		}
	}
}

func TestFlushRouteErrorIncrementsMetric(t *testing.T) {
	merger := NewMerger()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", LastPrice: 10, PreClose: 9, TimestampMs: 1}, "trace-a")
	idx := &errIndex{
		symGWs:  map[string][]string{"A_SHARE:600000": {"gw-a"}},
		slotErr: context.DeadlineExceeded,
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_quote_push_kafka_err", resilience.DefaultConfig(), nil))
	m := obs.NewMetrics()
	pm := NewPushMetrics(m)
	pipe := NewTickPipeline(nil, "g", time.Second, time.Second, merger, router, fakeSnapshotStore{}, pub, exec, pm, slog.Default())

	pipe.Flush(context.Background())

	if pub.batchCalls != 0 {
		t.Fatalf("expect no publish on route error, got %d", pub.batchCalls)
	}
	mfs, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := 0.0
	for _, mf := range mfs {
		if mf.GetName() == "quote_push_route_errors_total" {
			for _, metric := range mf.GetMetric() {
				got += metric.GetCounter().GetValue()
			}
		}
	}
	if got != 1 {
		t.Fatalf("expect route error metric=1, got %v", got)
	}
}

func TestTickE2ELatencyClampsFutureClock(t *testing.T) {
	if got := TickE2ELatencyMs(1000, 1500); got != 0 {
		t.Fatalf("expect future clock clamped to 0, got %v", got)
	}
	if got := TickE2ELatencyMs(1000, 1000); got != 0 {
		t.Fatalf("expect zero latency, got %v", got)
	}
	if got := TickE2ELatencyMs(1000, 750); got != 250 {
		t.Fatalf("expect 250ms latency, got %v", got)
	}
}

func TestFlushObservesTickE2ELatencyHistogramAndNoLegacyGauge(t *testing.T) {
	m := obs.NewMetrics()
	pm := NewPushMetrics(m)

	merger := NewMerger()
	now := time.Now()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: now.Add(-150 * time.Millisecond).UnixMilli()}, "")
	merger.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", TimestampMs: now.Add(time.Hour).UnixMilli()}, "")
	idx := &fakeIndex{
		symGWs: map[string][]string{
			"A_SHARE:600000": {"gw-a"},
			"HK:00700":       {"gw-b"},
		},
		gwSlots: map[string][]uint32{"gw-a": {1}, "gw-b": {7}},
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_quote_push_latency", resilience.DefaultConfig(), nil))
	pipe := NewTickPipeline(nil, "g", time.Second, time.Second, merger, router, fakeSnapshotStore{}, pub, exec, pm, slog.Default())

	pipe.setQueueDepth(merger.Len())
	pipe.Flush(context.Background())

	mfs, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	foundHist := false
	for _, mf := range mfs {
		if mf.GetName() == "quote_push_push_queue_depth" {
			t.Fatal("legacy quote_push_push_queue_depth gauge must be removed")
		}
		if mf.GetName() == "quote_push_tick_e2e_latency_ms" {
			foundHist = true
			h := mf.GetMetric()[0].GetHistogram()
			if h.GetSampleCount() != 2 {
				t.Fatalf("expect 2 latency samples, got %d", h.GetSampleCount())
			}
			if sum := h.GetSampleSum(); sum < 150 || sum > 5000 {
				t.Fatalf("expect clamped sample sum near 150ms, got %v", sum)
			}
		}
	}
	if !foundHist {
		t.Fatal("quote_push_tick_e2e_latency_ms not found")
	}
}

func TestFlushPublishesAvailableTargetsOnPartialRouteError(t *testing.T) {
	merger := NewMerger()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", LastPrice: 300, PreClose: 290, TimestampMs: 2}, "trace-p")
	idx := &partialErrIndex{
		symGWs:  map[string][]string{"HK:00700": {"ws-a", "ws-b"}},
		gwSlots: map[string][]uint32{"ws-a": {4}},
		failGW:  "ws-b",
	}
	router := NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	exec := resilience.NewExecutor(0, resilience.NewBreaker("test_quote_push_partial", resilience.DefaultConfig(), nil))
	pm := NewPushMetrics(obs.NewMetrics())
	pipe := NewTickPipeline(nil, "g", time.Second, time.Second, merger, router, fakeSnapshotStore{}, pub, exec, pm, slog.Default())

	pipe.Flush(context.Background())

	if pub.batchCalls != 1 || len(pub.records) != 1 || pub.records[0].Key != "4" {
		t.Fatalf("expected partial targets published, got batchCalls=%d records=%+v", pub.batchCalls, pub.records)
	}
}
