package infrastructure

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/market-worker/internal/application"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

type fakeCHBatch struct {
	chdriver.Batch
	store   *fakeCHConn
	query   string
	rows    [][]any
	aborted atomic.Bool
	sent    atomic.Bool
}

func (b *fakeCHBatch) Append(v ...any) error {
	b.rows = append(b.rows, append([]any(nil), v...))
	return nil
}

func (b *fakeCHBatch) Send() error {
	if b.store.failSend.Load() {
		return errors.New("clickhouse send failed")
	}
	b.sent.Store(true)
	b.store.mu.Lock()
	b.store.lastQuery = b.query
	b.store.writtenRows = append(b.store.writtenRows, b.rows...)
	b.store.mu.Unlock()
	return nil
}

func (b *fakeCHBatch) Abort() error {
	b.aborted.Store(true)
	b.store.aborts.Add(1)
	return nil
}

type fakeCHConn struct {
	chdriver.Conn
	mu          sync.Mutex
	lastQuery   string
	writtenRows [][]any
	failSend    atomic.Bool
	aborts      atomic.Int32
}

func (c *fakeCHConn) PrepareBatch(_ context.Context, query string, _ ...chdriver.PrepareBatchOption) (chdriver.Batch, error) {
	return &fakeCHBatch{store: c, query: query}, nil
}

func (c *fakeCHConn) Close() error { return nil }

func (c *fakeCHConn) totalRows() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.writtenRows)
}

func (c *fakeCHConn) snapshotRows() [][]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]any, len(c.writtenRows))
	copy(out, c.writtenRows)
	return out
}

type testKafkaConsumer struct {
	ch        chan kafka.Message
	mu        sync.Mutex
	committed []kafka.Message
}

func newTestKafkaConsumer(n int) *testKafkaConsumer {
	return &testKafkaConsumer{ch: make(chan kafka.Message, n)}
}

func (c *testKafkaConsumer) FetchMessage(ctx context.Context) (kafka.Message, error) {
	select {
	case <-ctx.Done():
		return kafka.Message{}, ctx.Err()
	case m := <-c.ch:
		return m, nil
	}
}

func (c *testKafkaConsumer) CommitMessages(_ context.Context, msgs ...kafka.Message) error {
	c.mu.Lock()
	c.committed = append(c.committed, msgs...)
	c.mu.Unlock()
	return nil
}

func (c *testKafkaConsumer) Close() error { return nil }

func (c *testKafkaConsumer) maxOffset(part int) (int64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var maxOff int64
	found := false
	for _, m := range c.committed {
		if m.Partition == part && (!found || m.Offset > maxOff) {
			maxOff = m.Offset
			found = true
		}
	}
	return maxOff, found
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

func TestClickHouseSinkMockAndPipelineBoundaries(t *testing.T) {
	conn := &fakeCHConn{}
	conn.failSend.Store(true)

	lazyCK := NewLazyStore(context.Background(), "clickhouse", "clickhouse://mock/default",
		func(context.Context, string) (*ClickHouseStore, error) { return &ClickHouseStore{conn: conn}, nil }, nil)
	defer lazyCK.Close()

	breaker := resilience.NewBreaker("test_ck", resilience.Config{MaxFailures: 10, Timeout: time.Second}, nil)
	ckSink := NewClickHouseTickSink(lazyCK, resilience.NewExecutor(0, breaker))

	consumer := newTestKafkaConsumer(16)
	p := application.NewBatchPipeline(application.BatchPipelineConfig[domain.TickRow]{
		Topic:          "tick_raw",
		BatchSize:      2,
		FlushInterval:  time.Hour,
		Decode:         application.DecodeTick,
		Sink:           ckSink,
		Consumer:       consumer,
		BackoffInitial: 5 * time.Millisecond,
		BackoffMax:     15 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	pushTick := func(offset int64, sym string) {
		raw, err := proto.Marshal(&hqv1.Tick{
			Market:      hqv1.Market_A_SHARE,
			Symbol:      sym,
			TimestampMs: 1700000000000 + offset,
			LastPrice:   12.34,
		})
		if err != nil {
			t.Fatalf("marshal tick: %v", err)
		}
		consumer.ch <- kafka.Message{Topic: "tick_raw", Partition: 0, Offset: offset, Value: raw}
	}

	pushTick(1, "600000")
	pushTick(2, "000001")
	waitFor(t, 2*time.Second, func() bool {
		return conn.aborts.Load() >= 2
	}, "clickhouse batch abort on send failure")

	if off, ok := consumer.maxOffset(0); ok {
		t.Fatalf("offset must not commit on ClickHouse Send failure, got %d", off)
	}

	conn.failSend.Store(false)
	waitFor(t, 2*time.Second, func() bool {
		off, ok := consumer.maxOffset(0)
		return ok && off == 2 && conn.totalRows() == 2
	}, "clickhouse batch committed after recovery")

	pushTick(3, "300750")
	waitFor(t, time.Second, func() bool { return len(consumer.ch) == 0 }, "third message fetched")
	time.Sleep(10 * time.Millisecond)
	cancel()
	<-done

	if conn.totalRows() != 3 {
		t.Fatalf("total ClickHouse rows=%d, want 3 after shutdown drain", conn.totalRows())
	}
	if off, ok := consumer.maxOffset(0); !ok || off != 3 {
		t.Fatalf("final committed offset=(%d,%v), want (3,true)", off, ok)
	}
}

func TestClickHouseAlertArchiveSinkWritesAlertEventDetail(t *testing.T) {
	conn := &fakeCHConn{}
	lazyCK := NewLazyStore(context.Background(), "clickhouse", "clickhouse://mock/default",
		func(context.Context, string) (*ClickHouseStore, error) { return &ClickHouseStore{conn: conn}, nil }, nil)
	defer lazyCK.Close()

	breaker := resilience.NewBreaker("test_ck_alert", resilience.Config{MaxFailures: 5, Timeout: time.Second}, nil)
	alertSink := NewClickHouseAlertSink(lazyCK, resilience.NewExecutor(0, breaker))

	consumer := newTestKafkaConsumer(8)
	p := application.NewBatchPipeline(application.BatchPipelineConfig[domain.AlertEventRow]{
		Topic:          "alert_event",
		BatchSize:      2,
		FlushInterval:  time.Hour,
		Decode:         application.DecodeAlertEvent,
		Sink:           alertSink,
		Consumer:       consumer,
		BackoffInitial: 5 * time.Millisecond,
		BackoffMax:     15 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	ts := int64(1700000000123)
	raw1, err := proto.Marshal(&hqv1.AlertEvent{
		EventId:    "ev-1",
		RuleId:     "rule-1",
		Market:     hqv1.Market_A_SHARE,
		Symbol:     "600519",
		DetailJson: `{"user_id":"u-1","price":1800.5,"channels":"ws,mail","status":"SENT"}`,
		TriggerTs:  ts,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw2, err := proto.Marshal(&hqv1.AlertEvent{
		EventId:    "ev-2",
		RuleId:     "rule-2",
		Market:     hqv1.Market_HK,
		Symbol:     "00700",
		DetailJson: `{"last_price":350.25}`,
		TriggerTs:  ts + 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	consumer.ch <- kafka.Message{Topic: "alert_event", Partition: 0, Offset: 1, Value: raw1}
	consumer.ch <- kafka.Message{Topic: "alert_event", Partition: 0, Offset: 2, Value: raw2}

	waitFor(t, 2*time.Second, func() bool {
		off, ok := consumer.maxOffset(0)
		return ok && off == 2 && conn.totalRows() == 2
	}, "clickhouse alert_event_detail batch write")

	cancel()
	<-done

	rows := conn.snapshotRows()
	if len(rows) != 2 {
		t.Fatalf("rows=%d want 2", len(rows))
	}
	if rows[0][0] != "ev-1" || rows[0][2] != "rule-1" || rows[0][3] != "u-1" || rows[0][6] != 1800.5 || rows[0][8] != "ws,mail" || rows[0][9] != "SENT" {
		t.Fatalf("unexpected row 0: %+v", rows[0])
	}
	if gotTS, ok := rows[0][7].(time.Time); !ok || !gotTS.Equal(time.UnixMilli(ts).UTC()) || gotTS.Location() != time.UTC {
		t.Fatalf("trigger_at=%v want UTC %v", rows[0][7], time.UnixMilli(ts).UTC())
	}
	if rows[1][6] != 350.25 || rows[1][9] != "TRIGGERED" {
		t.Fatalf("unexpected row 1: %+v", rows[1])
	}
}
