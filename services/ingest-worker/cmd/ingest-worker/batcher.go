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
type batcher[T any] struct {
	mu    sync.Mutex
	limit int
	rows  []T
	msgs  []kafka.Message
	trace string
	write func(context.Context, []T) error
	onErr func()
	log   *slog.Logger
	label string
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

// Flush 写 sink，成功后清空并调用 commit 提交本批全部消息 offset。
func (b *batcher[T]) Flush(ctx context.Context, commit func([]kafka.Message)) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.rows) == 0 {
		return true
	}
	if err := b.write(ctx, b.rows); err != nil {
		if b.onErr != nil {
			b.onErr()
		}
		obs.LoggerWithTrace(obs.WithTrace(ctx, b.trace), b.log).
			Error(b.label+" failed", "count", len(b.rows), "err", err)
		return false
	}
	msgs := b.msgs
	b.rows = b.rows[:0]
	b.msgs = b.msgs[:0]
	b.trace = ""
	if commit != nil && len(msgs) > 0 {
		commit(msgs)
	}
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
