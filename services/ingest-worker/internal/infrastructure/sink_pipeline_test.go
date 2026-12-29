package infrastructure

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	chdriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/ingest-worker/internal/application"
	"github.com/hqpush/gate/services/ingest-worker/internal/domain"
)

// --- Fake SQL Driver for DorisStore / DorisSink tests ---

type fakeDorisState struct {
	mu          sync.Mutex
	failOnExec  int32 // >0 时在第 N 次 ExecContext 返回错误
	execCalls   atomic.Int32
	commits     atomic.Int32
	rollbacks   atomic.Int32
	execArgLens []int
}

func (s *fakeDorisState) setFailOnExec(n int32) {
	s.mu.Lock()
	s.failOnExec = n
	s.mu.Unlock()
}

func (s *fakeDorisState) shouldFail(callNum int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failOnExec > 0 && callNum == s.failOnExec
}

type fakeDorisDriver struct{ state *fakeDorisState }

func (d *fakeDorisDriver) Open(string) (driver.Conn, error) {
	return &fakeDorisConn{state: d.state}, nil
}

type fakeDorisConn struct{ state *fakeDorisState }

func (c *fakeDorisConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *fakeDorisConn) Close() error                        { return nil }
func (c *fakeDorisConn) Begin() (driver.Tx, error)           { return &fakeDorisTx{state: c.state}, nil }
func (c *fakeDorisConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &fakeDorisTx{state: c.state}, nil
}
func (c *fakeDorisConn) ExecContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Result, error) {
	n := c.state.execCalls.Add(1)
	if c.state.shouldFail(n) {
		return nil, errors.New("doris chunk insert failed")
	}
	c.state.mu.Lock()
	c.state.execArgLens = append(c.state.execArgLens, len(args))
	c.state.mu.Unlock()
	return driver.RowsAffected(len(args) / 8), nil
}

type fakeDorisTx struct{ state *fakeDorisState }

func (t *fakeDorisTx) Commit() error   { t.state.commits.Add(1); return nil }
func (t *fakeDorisTx) Rollback() error { t.state.rollbacks.Add(1); return nil }

// --- Fake ClickHouse Conn & Batch for ClickHouseSink tests ---

type fakeCHBatch struct {
	chdriver.Batch
	store   *fakeCHConn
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
	writtenRows [][]any
	failSend    atomic.Bool
	aborts      atomic.Int32
}

func (c *fakeCHConn) PrepareBatch(_ context.Context, _ string, _ ...chdriver.PrepareBatchOption) (chdriver.Batch, error) {
	return &fakeCHBatch{store: c}, nil
}

func (c *fakeCHConn) Close() error { return nil }

func (c *fakeCHConn) totalRows() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.writtenRows)
}

// --- In-memory Kafka Consumer for Sink + BatchPipeline integration tests ---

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

func TestDorisSinkAndPipelinePartialChunkFailureRefusesCommit(t *testing.T) {
	state := &fakeDorisState{}
	// 205 行将拆为 2 个分片（200 + 5）：令第 2 次 ExecContext 失败，验证事务回滚且不提交 Kafka offset。
	state.setFailOnExec(2)

	drvName := fmt.Sprintf("fake_doris_%d", time.Now().UnixNano())
	sql.Register(drvName, &fakeDorisDriver{state: state})
	db, err := sql.Open(drvName, "")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	lazyDoris := NewLazyStore(context.Background(), "doris", "fake-dsn",
		func(context.Context, string) (*DorisStore, error) { return &DorisStore{db: db}, nil }, nil)
	defer lazyDoris.Close()

	breaker := resilience.NewBreaker("test_doris", resilience.Config{MaxFailures: 5, Timeout: time.Second}, nil)
	dorisSink := NewDorisSink(lazyDoris, resilience.NewExecutor(0, breaker))

	consumer := newTestKafkaConsumer(256)
	p := application.NewBatchPipeline(application.BatchPipelineConfig[domain.AlertEventRow]{
		Topic:          "alert_event",
		BatchSize:      205,
		FlushInterval:  time.Hour,
		Decode:         application.DecodeAlertEvent,
		Sink:           dorisSink,
		Consumer:       consumer,
		BackoffInitial: 5 * time.Millisecond,
		BackoffMax:     20 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	for i := 0; i < 205; i++ {
		raw, err := proto.Marshal(&hqv1.AlertEvent{
			EventId:   fmt.Sprintf("ev-%d", i),
			RuleId:    "r1",
			Version:   1,
			Market:    hqv1.Market_A_SHARE,
			Symbol:    "600519",
			Title:     "price alert",
			TriggerTs: 1700000000000 + int64(i),
		})
		if err != nil {
			t.Fatalf("marshal alert: %v", err)
		}
		consumer.ch <- kafka.Message{Topic: "alert_event", Partition: 0, Offset: int64(i + 1), Value: raw}
	}

	// 首次第 2 分片失败触发 Rollback，重试时第 3/4 次 Exec 成功提交。
	waitFor(t, 2*time.Second, func() bool {
		off, ok := consumer.maxOffset(0)
		return ok && off == 205
	}, "doris retry commit after partial chunk failure")

	if state.rollbacks.Load() < 1 {
		t.Fatalf("expected rollback on partial chunk failure, got %d", state.rollbacks.Load())
	}
	if state.commits.Load() != 1 {
		t.Fatalf("expected 1 successful commit, got %d", state.commits.Load())
	}
	if state.execCalls.Load() != 4 {
		t.Fatalf("expected 4 exec calls (2 failed tx + 2 succeeded tx), got %d", state.execCalls.Load())
	}

	cancel()
	<-done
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

	// 写入 2 条触发满批刷写，ClickHouse Send 失败必须 Abort 且拒绝提交 offset。
	pushTick(1, "600000")
	pushTick(2, "000001")
	waitFor(t, 2*time.Second, func() bool {
		return conn.aborts.Load() >= 2
	}, "clickhouse batch abort on send failure")

	if off, ok := consumer.maxOffset(0); ok {
		t.Fatalf("offset must not commit on ClickHouse Send failure, got %d", off)
	}

	// 恢复 ClickHouse Send -> 第 1 批成功落库并提交 offset=2。
	conn.failSend.Store(false)
	waitFor(t, 2*time.Second, func() bool {
		off, ok := consumer.maxOffset(0)
		return ok && off == 2 && conn.totalRows() == 2
	}, "clickhouse batch committed after recovery")

	// 追加第 3 条（不足批上限）后取消上下文 -> 验证停机冲刷将第 3 条落库并提交 offset=3。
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
