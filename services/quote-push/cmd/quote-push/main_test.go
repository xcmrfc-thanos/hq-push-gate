package main

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/quote-push/internal/application"
)

func TestOffsetPendingKeepsMaxOffsetPerPartition(t *testing.T) {
	p := &offsetPending{}
	p.Mark(kafka.Message{Partition: 0, Offset: 10})
	p.Mark(kafka.Message{Partition: 1, Offset: 3})
	p.Mark(kafka.Message{Partition: 0, Offset: 7}) // 低于分区0最高值，忽略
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
	p := &offsetPending{}
	if msgs := p.Take(); len(msgs) != 0 {
		t.Fatalf("expect empty on empty pending, got %+v", msgs)
	}
}

type fakePublisher struct {
	batchCalls int
	records    []kafkax.ProtoRecord
}

func (f *fakePublisher) PublishProto(context.Context, string, string, proto.Message) error {
	return nil
}

func (f *fakePublisher) PublishProtoBatch(_ context.Context, _ string, records []kafkax.ProtoRecord) error {
	f.batchCalls++
	f.records = append(f.records, records...)
	return nil
}

type fakeSnapshotStore struct{}

func (fakeSnapshotStore) WriteSnapshots(context.Context, []*hqv1.Tick) error { return nil }

type fakeRouteIndex struct {
	gws map[string][]string
}

func (f *fakeRouteIndex) SymbolGateways(_ context.Context, sym string) ([]string, error) {
	return f.gws[sym], nil
}
func (f *fakeRouteIndex) GatewaysOfSymbols(_ context.Context, syms []string) (map[string][]string, error) {
	out := make(map[string][]string, len(syms))
	for _, s := range syms {
		out[s] = f.gws[s]
	}
	return out, nil
}
func (f *fakeRouteIndex) GatewaySlots(_ context.Context, gw string) ([]uint32, error) {
	switch gw {
	case "gw-a":
		return []uint32{1, 2}, nil
	case "gw-b":
		return []uint32{7}, nil
	}
	return nil, nil
}

func TestFlushPublishesSingleBatch(t *testing.T) {
	merger := application.NewMerger()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", LastPrice: 10, PreClose: 9, TimestampMs: 1}, "trace-a")
	merger.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", LastPrice: 300, PreClose: 290, TimestampMs: 2}, "trace-b")
	idx := &fakeRouteIndex{gws: map[string][]string{
		"A_SHARE:600000": {"gw-a"},
		"HK:00700":       {"gw-b"},
	}}
	router := application.NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	breaker := resilience.NewBreaker("test_quote_push_kafka", resilience.DefaultConfig(), nil)
	published := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_published_total"}, []string{"slot"})
	snapErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_snap_errs_total"}, []string{})
	routeErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_route_errs_total"}, []string{})

	flush(context.Background(), merger, router, fakeSnapshotStore{}, pub, breaker, published, snapErrs, routeErrs, slog.Default())

	if pub.batchCalls != 1 {
		t.Fatalf("expect single PublishProtoBatch call, got %d", pub.batchCalls)
	}
	if len(pub.records) != 2 {
		t.Fatalf("expect 2 batch records, got %d", len(pub.records))
	}
	for _, r := range pub.records {
		msg, ok := r.Msg.(*hqv1.WsPushMsg)
		if !ok {
			t.Fatalf("unexpected record msg type %T", r.Msg)
		}
		if msg.Payload == nil {
			t.Fatalf("record %s missing payload", r.Key)
		}
	}
}

func TestKlinePublishedMetricWithSlotLabelDoesNotPanic(t *testing.T) {
	klinePublished := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_kline_published_total"}, []string{"slot"})
	// 回归：此前 WithLabelValues() 缺少 slot 标签参数导致 K 线消费必现 panic
	incKlinePublished(klinePublished, "7")
	incKlinePublished(klinePublished, "8")
}

type failingRouteIndex struct {
	gws map[string][]string
}

func (f *failingRouteIndex) SymbolGateways(_ context.Context, sym string) ([]string, error) {
	return f.gws[sym], nil
}
func (f *failingRouteIndex) GatewaysOfSymbols(_ context.Context, syms []string) (map[string][]string, error) {
	out := make(map[string][]string, len(syms))
	for _, s := range syms {
		out[s] = f.gws[s]
	}
	return out, nil
}
func (f *failingRouteIndex) GatewaySlots(context.Context, string) ([]uint32, error) {
	return nil, context.DeadlineExceeded
}

// 回归：路由槽位查询失败时 flush 不计入发布，并递增路由失败指标。
func TestFlushRouteErrorIncrementsMetric(t *testing.T) {
	merger := application.NewMerger()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", LastPrice: 10, PreClose: 9, TimestampMs: 1}, "trace-a")
	idx := &failingRouteIndex{gws: map[string][]string{"A_SHARE:600000": {"gw-a"}}}
	router := application.NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	breaker := resilience.NewBreaker("test_quote_push_kafka_err", resilience.DefaultConfig(), nil)
	published := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_published_err_total"}, []string{"slot"})
	snapErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_snap_errs_err_total"}, []string{})
	routeErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_route_errs_err_total"}, []string{})

	flush(context.Background(), merger, router, fakeSnapshotStore{}, pub, breaker, published, snapErrs, routeErrs, slog.Default())

	if pub.batchCalls != 0 {
		t.Fatalf("expect no publish on route error, got %d", pub.batchCalls)
	}
	reg := prometheus.NewRegistry()
	if err := reg.Register(routeErrs); err != nil {
		t.Fatal(err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := 0.0
	for _, mf := range mfs {
		for _, m := range mf.GetMetric() {
			got += m.GetCounter().GetValue()
		}
	}
	if got != 1 {
		t.Fatalf("expect route error metric incremented to 1, got %v", got)
	}
}

func TestTickE2ELatencyClampsFutureClock(t *testing.T) {
	if got := tickE2ELatencyMs(1000, 1500); got != 0 {
		t.Fatalf("expect future clock clamped to 0, got %v", got)
	}
	if got := tickE2ELatencyMs(1000, 1000); got != 0 {
		t.Fatalf("expect zero latency, got %v", got)
	}
	if got := tickE2ELatencyMs(1000, 750); got != 250 {
		t.Fatalf("expect 250ms latency, got %v", got)
	}
}

func TestMergerAddSignalsMergedTicks(t *testing.T) {
	m := application.NewMerger()
	if m.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: 100}, "") {
		t.Fatal("first add for a symbol must not count as merged")
	}
	// 更新为同一 symbol 的更新 tick：合并旧 tick，计一次省流。
	if !m.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: 200}, "") {
		t.Fatal("newer tick replacing existing symbol must count as merged")
	}
	// 旧/重复 tick 被丢弃：同样属于合并省流。
	if !m.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: 150}, "") {
		t.Fatal("stale tick dropped by existing symbol must count as merged")
	}
	// 不同 symbol 首次写入不计合并。
	if m.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", TimestampMs: 100}, "") {
		t.Fatal("first add for another symbol must not count as merged")
	}
}

func TestFlushObservesTickE2ELatencyHistogram(t *testing.T) {
	hist := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "test_quote_push_tick_e2e_latency_ms",
		Buckets: tickE2ELatencyBuckets,
	}, []string{})
	reg := prometheus.NewRegistry()
	if err := reg.Register(hist); err != nil {
		t.Fatal(err)
	}

	merger := application.NewMerger()
	now := time.Now()
	merger.Add(&hqv1.Tick{Market: hqv1.Market_A_SHARE, Symbol: "600000", TimestampMs: now.Add(-150 * time.Millisecond).UnixMilli()}, "")
	// 未来时钟：必须 clamp 为 0 而非负值/异常大偏移。
	merger.Add(&hqv1.Tick{Market: hqv1.Market_HK, Symbol: "00700", TimestampMs: now.Add(time.Hour).UnixMilli()}, "")
	idx := &fakeRouteIndex{gws: map[string][]string{
		"A_SHARE:600000": {"gw-a"},
		"HK:00700":       {"gw-b"},
	}}
	router := application.NewRouter(idx, time.Minute)
	pub := &fakePublisher{}
	breaker := resilience.NewBreaker("test_quote_push_latency", resilience.DefaultConfig(), nil)
	published := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_latency_published_total"}, []string{"slot"})
	snapErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_latency_snap_errs_total"}, []string{})
	routeErrs := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "test_quote_push_latency_route_errs_total"}, []string{})

	flush(context.Background(), merger, router, fakeSnapshotStore{}, pub, breaker, published, snapErrs, routeErrs, slog.Default(), flushMetrics{e2eLatency: hist})

	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	if len(mfs) != 1 || len(mfs[0].GetMetric()) != 1 {
		t.Fatalf("expect one histogram series, got %+v", mfs)
	}
	h := mfs[0].GetMetric()[0].GetHistogram()
	if h.GetSampleCount() != 2 {
		t.Fatalf("expect 2 latency samples, got %d", h.GetSampleCount())
	}
	wantBuckets := []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2000}
	if len(h.GetBucket()) != len(wantBuckets) {
		t.Fatalf("expect %d buckets, got %d", len(wantBuckets), len(h.GetBucket()))
	}
	for i, ub := range wantBuckets {
		if h.GetBucket()[i].GetUpperBound() != ub {
			t.Fatalf("bucket[%d] upper bound = %v, want %v", i, h.GetBucket()[i].GetUpperBound(), ub)
		}
	}
	// 仅过去 tick 贡献延迟（~150ms），未来 tick clamp 为 0。
	if sum := h.GetSampleSum(); sum < 150 || sum > 5000 {
		t.Fatalf("expect clamped sample sum near 150ms, got %v", sum)
	}
}

func TestSetQueueDepthGaugeSamples(t *testing.T) {
	queueDepth := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "test_quote_push_queue_depth"}, nil)
	legacy := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "test_quote_push_push_queue_depth"}, nil)
	setQueueDepth(queueDepth, legacy, 7)
	reg := prometheus.NewRegistry()
	if err := reg.Register(queueDepth); err != nil {
		t.Fatal(err)
	}
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	if got := mfs[0].GetMetric()[0].GetGauge().GetValue(); got != 7 {
		t.Fatalf("expect queue depth gauge 7, got %v", got)
	}
	legacyReg := prometheus.NewRegistry()
	if err := legacyReg.Register(legacy); err != nil {
		t.Fatal(err)
	}
	lmfs, err := legacyReg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	if got := lmfs[0].GetMetric()[0].GetGauge().GetValue(); got != 7 {
		t.Fatalf("expect legacy queue depth gauge 7, got %v", got)
	}
}
