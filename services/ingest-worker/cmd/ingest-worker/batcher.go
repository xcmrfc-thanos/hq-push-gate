package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/obs"
)

// batcher 线程安全的批量缓冲：只有成功写入 sink 后才清空 rows 并提交对应 Kafka offset。
// 失败保留 rows/msgs（并限制继续拉取的节奏）避免静默丢数据和内存无界增长。
// Flush 持 mu 仅做批次切出/归还（微秒级），网络 write 与 commit 在锁外执行，避免阻塞 Add。
type batcher[T any] struct {
	mu      sync.Mutex
	flushMu sync.Mutex // 串行化并发 Flush（定时器与满批背压/最终 flush），不影响 Add
	limit   int
	rows    []T
	msgs    []kafka.Message
	trace   string
	write   func(context.Context, []T) error
	onErr   func()
	log     *slog.Logger
	label   string
}

func newBatcher[T any](limit int, label string, log *slog.Logger,
	write func(context.Context, []T) error, onErr func()) *batcher[T] {
	if limit <= 0 {
		limit = 1
	}
	return &batcher[T]{
		limit: limit, rows: make([]T, 0, limit), msgs: make([]kafka.Message, 0, limit),
		write: write, onErr: onErr, log: log, label: label,
	}
}

// Add 追加一条记录；返回是否达到批量上限。
func (b *batcher[T]) Add(row T, m kafka.Message, trace string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.rows) == 0 && trace != "" {
		b.trace = trace
	}
	b.rows = append(b.rows, row)
	b.msgs = append(b.msgs, m)
	return len(b.rows) >= b.limit
}

// Flush 写 sink，成功后提交本批全部消息 offset。
// 网络 write/commit 在锁外执行；失败时把切出的批次按原顺序合并回缓冲区等待重试。
func (b *batcher[T]) Flush(ctx context.Context, commit func([]kafka.Message)) bool {
	b.flushMu.Lock()
	defer b.flushMu.Unlock()

	b.mu.Lock()
	if len(b.rows) == 0 {
		b.mu.Unlock()
		return true
	}
	rows := b.rows
	msgs := b.msgs
	trace := b.trace
	// 立即替换为新空切片释放锁，写网络期间 Add 可继续缓冲后续消息
	b.rows = make([]T, 0, b.limit)
	b.msgs = make([]kafka.Message, 0, b.limit)
	b.trace = ""
	b.mu.Unlock()

	if err := b.write(ctx, rows); err != nil {
		if b.onErr != nil {
			b.onErr()
		}
		obs.LoggerWithTrace(obs.WithTrace(ctx, trace), b.log).
			Error(b.label+" failed", "count", len(rows), "err", err)
		b.mu.Lock()
		failedRows := make([]T, 0, len(rows)+len(b.rows))
		failedRows = append(failedRows, rows...)
		failedRows = append(failedRows, b.rows...)
		b.rows = failedRows
		failedMsgs := make([]kafka.Message, 0, len(msgs)+len(b.msgs))
		failedMsgs = append(failedMsgs, msgs...)
		failedMsgs = append(failedMsgs, b.msgs...)
		b.msgs = failedMsgs
		if b.trace == "" {
			b.trace = trace
		}
		b.mu.Unlock()
		return false
	}
	// 写成功：旧 rows 引用清空帮助 GC；msgs 仍用于 commit，提交后再清空
	clear(rows)
	if commit != nil && len(msgs) > 0 {
		commit(msgs)
	}
	clear(msgs)
	return true
}

// FlushWithRetry 阻塞式重试直到写入成功或 ctx 取消，用于批量满时施加背压。
func (b *batcher[T]) FlushWithRetry(ctx context.Context, commit func([]kafka.Message)) bool {
	backoff := 200 * time.Millisecond
	for {
		if b.Flush(ctx, commit) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

func commitMessages(reader *kafka.Reader, log *slog.Logger) func([]kafka.Message) {
	return func(msgs []kafka.Message) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := reader.CommitMessages(ctx, msgs...); err != nil {
			log.Warn("commit offsets failed (replay may duplicate, sinks idempotent)", "count", len(msgs), "err", err)
		}
	}
}
