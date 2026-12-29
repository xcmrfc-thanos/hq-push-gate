// Package application 编排 ingest-worker 通用批处理落库流水线与线程安全批量缓冲器。
package application

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/segmentio/kafka-go"

	"github.com/hqpush/gate/packages/obs"
)

// Batcher 线程安全的泛型批量缓冲器：仅当下游写入成功后才按分区提交最高 offset；
// 写入失败时按原顺序归还数据与分区位移等待重试，避免静默丢数据。
type Batcher[T any] struct {
	mu        sync.Mutex
	flushMu   sync.Mutex // 串行化并发 Flush（定时刷写与满批背压/退出冲刷），不阻塞 Add
	limit     int
	rows      []T
	offsets   map[int]kafka.Message // 每个分区仅保留最高 offset，避免提交数千条冗余消息
	trace     string
	write     func(context.Context, []T) error
	onErr     func()
	log       *slog.Logger
	label     string
	retryBase time.Duration
	retryMax  time.Duration
}

// NewBatcher 创建指定批上限的泛型批量缓冲器。
func NewBatcher[T any](
	limit int,
	label string,
	log *slog.Logger,
	write func(context.Context, []T) error,
	onErr func(),
) *Batcher[T] {
	if limit <= 0 {
		limit = 1
	}
	return &Batcher[T]{
		limit:     limit,
		rows:      make([]T, 0, limit),
		offsets:   make(map[int]kafka.Message),
		write:     write,
		onErr:     onErr,
		log:       log,
		label:     label,
		retryBase: 200 * time.Millisecond,
		retryMax:  5 * time.Second,
	}
}

// Add 追加一条记录并更新该分区的最高 offset；返回是否已达到批上限。
func (b *Batcher[T]) Add(row T, m kafka.Message, trace string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.rows) == 0 && trace != "" {
		b.trace = trace
	}
	b.rows = append(b.rows, row)
	updateMaxOffset(b.offsets, m)
	return len(b.rows) >= b.limit
}

// Flush 将当前缓冲批次写入下游并在成功后提交各分区最高 offset；
// 网络写库与位移提交在锁外执行，失败时将本批数据按原顺序归还缓冲。
func (b *Batcher[T]) Flush(ctx context.Context, commit func([]kafka.Message)) bool {
	b.flushMu.Lock()
	defer b.flushMu.Unlock()

	b.mu.Lock()
	if len(b.rows) == 0 {
		b.mu.Unlock()
		return true
	}
	rows := b.rows
	offsets := b.offsets
	trace := b.trace
	b.rows = make([]T, 0, b.limit)
	b.offsets = make(map[int]kafka.Message)
	b.trace = ""
	b.mu.Unlock()

	if err := b.write(ctx, rows); err != nil {
		if b.onErr != nil {
			b.onErr()
		}
		if b.log != nil {
			obs.LoggerWithTrace(obs.WithTrace(ctx, trace), b.log).
				Error(b.label+" failed", "count", len(rows), "err", err)
		}
		b.mu.Lock()
		mergedRows := make([]T, 0, len(rows)+len(b.rows))
		mergedRows = append(mergedRows, rows...)
		mergedRows = append(mergedRows, b.rows...)
		b.rows = mergedRows
		for _, m := range offsets {
			updateMaxOffset(b.offsets, m)
		}
		if b.trace == "" {
			b.trace = trace
		}
		b.mu.Unlock()
		return false
	}

	clear(rows)
	if commit != nil && len(offsets) > 0 {
		msgs := make([]kafka.Message, 0, len(offsets))
		for _, m := range offsets {
			msgs = append(msgs, m)
		}
		commit(msgs)
	}
	clear(offsets)
	return true
}

// FlushWithRetry 以指数退避（默认 200ms 起翻倍，封顶 5s）阻塞重试直到刷写成功或 ctx 取消。
func (b *Batcher[T]) FlushWithRetry(ctx context.Context, commit func([]kafka.Message)) bool {
	backoff := b.retryBase
	if backoff <= 0 {
		backoff = 200 * time.Millisecond
	}
	maxBackoff := b.retryMax
	if maxBackoff < backoff {
		maxBackoff = max(5*time.Second, backoff)
	}
	for {
		if b.Flush(ctx, commit) {
			return true
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func updateMaxOffset(offsets map[int]kafka.Message, m kafka.Message) {
	if cur, ok := offsets[m.Partition]; !ok || m.Offset > cur.Offset {
		offsets[m.Partition] = m
	}
}

type offsetCommitter interface {
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
}

func commitMessages(reader offsetCommitter, log *slog.Logger) func([]kafka.Message) {
	return func(msgs []kafka.Message) {
		if len(msgs) == 0 || reader == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := reader.CommitMessages(ctx, msgs...); err != nil && log != nil {
			log.Warn("commit offsets failed", "count", len(msgs), "err", err)
		}
	}
}
