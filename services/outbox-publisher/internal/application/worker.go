package application

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/hqpush/gate/services/outbox-publisher/internal/domain"
)

// WorkerConfig 后台轮询与生命周期清理协程参数。
type WorkerConfig struct {
	PollInterval    time.Duration
	BatchSize       int
	Retention       time.Duration
	CleanupInterval time.Duration
	CleanupBatch    int
}

// Worker 管理 outbox 轮询发布与已发布事件生命周期清理后台循环。
type Worker struct {
	store     OutboxStore
	processor *EventProcessor
	log       *slog.Logger
	cfg       WorkerConfig
	onCleaned func(int64)
}

// NewWorker 创建 outbox 后台工作器。
func NewWorker(store OutboxStore, processor *EventProcessor, log *slog.Logger, cfg WorkerConfig, onCleaned func(int64)) *Worker {
	return &Worker{
		store:     store,
		processor: processor,
		log:       log,
		cfg:       cfg,
		onCleaned: onCleaned,
	}
}

// Start 启动轮询与清理两个后台协程，并在 ctx 取消时优雅退出，通过返回值等待两者结束。
func (w *Worker) Start(ctx context.Context) func() {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		w.runPollLoop(ctx)
	}()
	go func() {
		defer wg.Done()
		w.runCleanupLoop(ctx)
	}()
	return wg.Wait
}

func (w *Worker) runPollLoop(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			rows, err := w.store.ClaimPending(ctx, w.cfg.BatchSize, domain.MaxRetry)
			if err != nil {
				if ctx.Err() == nil && w.log != nil {
					w.log.Error("query outbox failed", "err", err)
				}
				continue
			}
			for _, row := range rows {
				w.processor.Process(ctx, row)
			}
		}
	}
}

// runCleanupLoop 分批清理超过保留期的 PUBLISHED 事件（见 docs/architecture/03-data-and-contracts.md），
// PENDING/FAILED 保留供排查与重放，单批受限以控制事务锁窗口。
func (w *Worker) runCleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(w.cfg.CleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			before := time.Now().Add(-w.cfg.Retention)
			var total int64
			for {
				n, err := w.store.CleanupBefore(ctx, before, w.cfg.CleanupBatch)
				if err != nil {
					if ctx.Err() == nil && w.log != nil {
						w.log.Error("cleanup outbox failed", "err", err)
					}
					break
				}
				total += n
				if n < int64(w.cfg.CleanupBatch) {
					break
				}
			}
			if total > 0 {
				if w.onCleaned != nil {
					w.onCleaned(total)
				}
				if w.log != nil {
					w.log.Info("outbox cleanup done", "deleted", total, "before", before.Format(time.RFC3339))
				}
			}
		}
	}
}
