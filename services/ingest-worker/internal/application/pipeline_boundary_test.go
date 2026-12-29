package application

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/obs"
)

type memConsumer struct {
	ch        chan kafka.Message
	mu        sync.Mutex
	committed []kafka.Message
	closed    atomic.Bool
}

func newMemConsumer(buf int) *memConsumer {
	return &memConsumer{ch: make(chan kafka.Message, buf)}
}

func (c *memConsumer) push(m kafka.Message) { c.ch <- m }

func (c *memConsumer) FetchMessage(ctx context.Context) (kafka.Message, error) {
	select {
	case <-ctx.Done():
		return kafka.Message{}, ctx.Err()
	case m := <-c.ch:
		return m, nil
	}
}

func (c *memConsumer) CommitMessages(_ context.Context, msgs ...kafka.Message) error {
	c.mu.Lock()
	c.committed = append(c.committed, msgs...)
	c.mu.Unlock()
	return nil
}

func (c *memConsumer) Close() error {
	c.closed.Store(true)
	return nil
}

func (c *memConsumer) committedSnapshot() []kafka.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]kafka.Message, len(c.committed))
	copy(out, c.committed)
	return out
}

func (c *memConsumer) maxCommittedByPartition() map[int]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[int]int64)
	for _, m := range c.committed {
		if cur, ok := out[m.Partition]; !ok || m.Offset > cur {
			out[m.Partition] = m.Offset
		}
	}
	return out
}

type syncRecordingSink struct {
	mu      sync.Mutex
	batches [][]int
	failFn  func(attempt int, rows []int) error
	attempt int
}

func (s *syncRecordingSink) Name() string { return "recording_sink" }

func (s *syncRecordingSink) Write(_ context.Context, rows []int) error {
	s.mu.Lock()
	s.attempt++
	att := s.attempt
	failFn := s.failFn
	s.mu.Unlock()
	if failFn != nil {
		if err := failFn(att, rows); err != nil {
			return err
		}
	}
	cp := append([]int(nil), rows...)
	s.mu.Lock()
	s.batches = append(s.batches, cp)
	s.mu.Unlock()
	return nil
}

func (s *syncRecordingSink) allRows() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for _, b := range s.batches {
		out = append(out, b...)
	}
	return out
}

func (s *syncRecordingSink) batchCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.batches)
}

func decodeInt(raw []byte) (int, string, error) {
	v, err := strconv.Atoi(string(raw))
	if err != nil {
		return 0, "", err
	}
	return v, "", nil
}

func waitCond(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", msg)
}

func TestBatchPipelineBatchSizeFlushAndHighWaterCommit(t *testing.T) {
	consumer := newMemConsumer(16)
	sink := &syncRecordingSink{}
	m := NewIngestMetrics(obs.NewMetrics())

	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:         "tick_raw",
		BatchSize:     4,
		FlushInterval: time.Hour, // 禁用定时刷写，仅验证满批触发
		Decode:        decodeInt,
		Sink:          sink,
		Consumer:      consumer,
		Consumed:      m.TicksIn,
		Written:       m.TicksWritten,
		WriteErrs:     m.WriteErrs,
		Log:           slog.Default(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 1, Value: []byte("10")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 1, Offset: 5, Value: []byte("20")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 2, Value: []byte("30")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 1, Offset: 8, Value: []byte("40")})

	waitCond(t, 2*time.Second, func() bool {
		return sink.batchCount() == 1 && len(consumer.committedSnapshot()) == 2
	}, "batch-size flush and per-partition high-water commit")

	if got := sink.allRows(); !reflect.DeepEqual(got, []int{10, 20, 30, 40}) {
		t.Fatalf("rows=%v, want [10 20 30 40]", got)
	}
	byPart := consumer.maxCommittedByPartition()
	if byPart[0] != 2 || byPart[1] != 8 {
		t.Fatalf("committed offsets=%v, want p0=2 p1=8", byPart)
	}

	cancel()
	<-done
	if !consumer.closed.Load() {
		t.Fatal("consumer must be closed on shutdown")
	}
}

func TestBatchPipelineIntervalFlush(t *testing.T) {
	consumer := newMemConsumer(8)
	sink := &syncRecordingSink{}

	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:         "tick_raw",
		BatchSize:     100, // 远大于消息数，确保仅由 FlushInterval 触发
		FlushInterval: 20 * time.Millisecond,
		Decode:        decodeInt,
		Sink:          sink,
		Consumer:      consumer,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 10, Value: []byte("1")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 11, Value: []byte("2")})

	waitCond(t, 2*time.Second, func() bool {
		return len(sink.allRows()) == 2 && consumer.maxCommittedByPartition()[0] == 11
	}, "interval flush of partial batch")

	cancel()
	<-done
}

func TestBatchPipelineGracefulShutdownDrain(t *testing.T) {
	consumer := newMemConsumer(8)
	sink := &syncRecordingSink{}
	consumed := make(chan struct{}, 2)

	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:         "tick_raw",
		BatchSize:     50,
		FlushInterval: time.Hour,
		Decode: func(raw []byte) (int, string, error) {
			v, tid, err := decodeInt(raw)
			if err == nil {
				consumed <- struct{}{}
			}
			return v, tid, err
		},
		Sink:     sink,
		Consumer: consumer,
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 21, Value: []byte("101")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 22, Value: []byte("102")})

	// 等待两条消息进入批缓冲（此时未触发刷写）。
	<-consumed
	<-consumed
	if len(sink.allRows()) != 0 {
		t.Fatalf("rows flushed prematurely: %v", sink.allRows())
	}

	// 取消上下文触发优雅停机最终冲刷。
	cancel()
	<-done

	if got := sink.allRows(); !reflect.DeepEqual(got, []int{101, 102}) {
		t.Fatalf("shutdown drain rows=%v, want [101 102]", got)
	}
	if got := consumer.maxCommittedByPartition()[0]; got != 22 {
		t.Fatalf("shutdown drain committed offset=%d, want 22", got)
	}
}

func TestBatchPipelinePartialSinkFailureRefusesOffsetCommit(t *testing.T) {
	consumer := newMemConsumer(16)
	var allowSecondBatch atomic.Bool
	var failedAttempts atomic.Int32

	sink := &syncRecordingSink{
		failFn: func(attempt int, _ []int) error {
			// 第 1 批成功；第 2 批在 allowSecondBatch=false 时拒绝写入。
			if attempt >= 2 && !allowSecondBatch.Load() {
				failedAttempts.Add(1)
				return errors.New("partial sink write failed")
			}
			return nil
		},
	}

	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:          "tick_raw",
		BatchSize:      2,
		FlushInterval:  time.Hour,
		Decode:         decodeInt,
		Sink:           sink,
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

	// 第 1 批：正常成功提交 offset=2。
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 1, Value: []byte("1")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 2, Value: []byte("2")})
	waitCond(t, 2*time.Second, func() bool {
		return consumer.maxCommittedByPartition()[0] == 2
	}, "first batch committed")

	// 第 2 批：Sink 持续报错 -> 严禁提交 offset 3/4。
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 3, Value: []byte("3")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 4, Value: []byte("4")})
	waitCond(t, 2*time.Second, func() bool {
		return failedAttempts.Load() >= 3
	}, "second batch retries on sink failure")

	if got := consumer.maxCommittedByPartition()[0]; got != 2 {
		t.Fatalf("failed batch must refuse offset commit: got committed=%d, want 2", got)
	}

	// 放行恢复后，第 2 批按原顺序落库并提交 offset=4。
	allowSecondBatch.Store(true)
	waitCond(t, 2*time.Second, func() bool {
		return consumer.maxCommittedByPartition()[0] == 4
	}, "second batch committed after sink recovery")

	if got := sink.allRows(); !reflect.DeepEqual(got, []int{1, 2, 3, 4}) {
		t.Fatalf("rows=%v, want [1 2 3 4]", got)
	}

	cancel()
	<-done
}

type backoffRecordingDLQ struct {
	mu       sync.Mutex
	failLeft int
	attempts []time.Time
	keys     []string
}

func (d *backoffRecordingDLQ) DeadLetterWithErr(_ context.Context, _ string, key, _ []byte, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.attempts = append(d.attempts, time.Now())
	if d.failLeft > 0 {
		d.failLeft--
		return errors.New("transient dlq outage")
	}
	d.keys = append(d.keys, string(key))
	return nil
}

func (d *backoffRecordingDLQ) attemptCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.attempts)
}

func TestBatchPipelinePoisonDLQExponentialBackoffKeepsLoopAlive(t *testing.T) {
	consumer := newMemConsumer(16)
	sink := &syncRecordingSink{}
	dlq := &backoffRecordingDLQ{failLeft: 3}

	p := NewBatchPipeline(BatchPipelineConfig[int]{
		Topic:          "tick_raw",
		BatchSize:      2,
		FlushInterval:  20 * time.Millisecond,
		Decode:         decodeInt,
		Sink:           sink,
		DLQ:            dlq,
		Consumer:       consumer,
		BackoffInitial: 5 * time.Millisecond,
		BackoffMax:     40 * time.Millisecond,
		Log:            slog.Default(),
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()

	// 有效消息 1 -> 毒丸消息 2 -> 后续有效消息 3、4（验证 DLQ 瞬断恢复后消费主循环依然存活）。
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 100, Key: []byte("k100"), Value: []byte("10")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 101, Key: []byte("poison-101"), Value: []byte("not-a-number")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 102, Key: []byte("k102"), Value: []byte("20")})
	consumer.push(kafka.Message{Topic: "tick_raw", Partition: 0, Offset: 103, Key: []byte("k103"), Value: []byte("30")})

	waitCond(t, 3*time.Second, func() bool {
		return len(sink.allRows()) == 3 && consumer.maxCommittedByPartition()[0] == 103
	}, "loop stays alive after transient DLQ failures and commits post-poison messages")

	if got := sink.allRows(); !reflect.DeepEqual(got, []int{10, 20, 30}) {
		t.Fatalf("rows=%v, want [10 20 30]", got)
	}
	if got := dlq.attemptCount(); got != 4 {
		t.Fatalf("dlq attempts=%d, want 4 (3 failures + 1 success)", got)
	}

	dlq.mu.Lock()
	attempts := append([]time.Time(nil), dlq.attempts...)
	keys := append([]string(nil), dlq.keys...)
	dlq.mu.Unlock()

	if !reflect.DeepEqual(keys, []string{"poison-101"}) {
		t.Fatalf("dlq delivered keys=%v, want [poison-101]", keys)
	}
	// 验证退避总时长覆盖 5ms + 10ms + 20ms = 35ms 指数退避曲线（允许调度抖动，下限 >= 25ms）。
	if totalWait := attempts[len(attempts)-1].Sub(attempts[0]); totalWait < 25*time.Millisecond {
		t.Fatalf("expected exponential backoff wait >= 25ms across 3 retries, got %v", totalWait)
	}

	// 验证提交顺序包含：先刷写 offset 100 -> 再提交毒丸 101 -> 再提交后续批次 103。
	committed := consumer.committedSnapshot()
	offsets := make([]int64, 0, len(committed))
	for _, m := range committed {
		offsets = append(offsets, m.Offset)
	}
	if len(offsets) < 3 || offsets[0] != 100 || offsets[1] != 101 || offsets[len(offsets)-1] != 103 {
		t.Fatalf("unexpected commit sequence: %v, want [100 101 ... 103]", offsets)
	}

	cancel()
	<-done
}
