package application

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
)

// MaintenanceStore 后台数据生命周期维护所需的持久化能力。
type MaintenanceStore interface {
	ExpireStale(ctx context.Context, now time.Time, window time.Duration) (int64, error)
	CleanupSendLogsBefore(ctx context.Context, before time.Time, limit int) (int64, error)
	CleanupAlertRecordsBefore(ctx context.Context, before time.Time, limit int) (int64, error)
}

// MaintenanceConfig 后台过期扫描与历史数据清理配置。
type MaintenanceConfig struct {
	ExpireInterval       time.Duration
	CleanupInterval      time.Duration
	AlertWindow          time.Duration
	SendLogRetention     time.Duration
	AlertRecordRetention time.Duration
	CleanupBatchLimit    int
}

// MaintenanceRunner 管理超窗过期扫描与数据清理后台协程，通过 WaitGroup 保证停机完整收敛。
type MaintenanceRunner struct {
	store            MaintenanceStore
	cfg              MaintenanceConfig
	log              *slog.Logger
	cleanedSendLogs  *prometheus.CounterVec
	cleanedAlertRecs *prometheus.CounterVec
	wg               sync.WaitGroup
}

// NewMaintenanceRunner 构造后台维护运行器。
func NewMaintenanceRunner(store MaintenanceStore, cfg MaintenanceConfig, log *slog.Logger, m *obs.Metrics) *MaintenanceRunner {
	if cfg.ExpireInterval <= 0 {
		cfg.ExpireInterval = 10 * time.Minute
	}
	if cfg.CleanupInterval <= 0 {
		cfg.CleanupInterval = time.Hour
	}
	if cfg.CleanupBatchLimit <= 0 {
		cfg.CleanupBatchLimit = 1000
	}
	if log == nil {
		log = slog.Default()
	}
	return &MaintenanceRunner{
		store:            store,
		cfg:              cfg,
		log:              log,
		cleanedSendLogs:  m.Counter("notify_send_log_cleanup_total", "清理的 notify_send_log 条数"),
		cleanedAlertRecs: m.Counter("notify_alert_record_cleanup_total", "清理的 alert_record 终态条数"),
	}
}

// Start 启动超窗过期扫描与历史清理协程，由 ctx 取消驱动优雅退出。
func (r *MaintenanceRunner) Start(ctx context.Context) {
	r.wg.Add(2)
	go r.runExpireLoop(ctx)
	go r.runCleanupLoop(ctx)
}

// Wait 阻塞直到全部后台维护协程退出。
func (r *MaintenanceRunner) Wait() {
	r.wg.Wait()
}

func (r *MaintenanceRunner) runExpireLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.cfg.ExpireInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := r.store.ExpireStale(ctx, time.Now(), r.cfg.AlertWindow)
			if err != nil {
				r.log.Error("expire stale failed", "err", err)
				continue
			}
			if n > 0 {
				r.log.Info("expired stale deliveries", "count", n)
			}
		}
	}
}

func (r *MaintenanceRunner) runCleanupLoop(ctx context.Context) {
	defer r.wg.Done()
	ticker := time.NewTicker(r.cfg.CleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.cleanupOnce(ctx)
		}
	}
}

func (r *MaintenanceRunner) cleanupOnce(ctx context.Context) {
	before := time.Now().Add(-r.cfg.SendLogRetention)
	var sendTotal int64
	for {
		n, err := r.store.CleanupSendLogsBefore(ctx, before, r.cfg.CleanupBatchLimit)
		if err != nil {
			r.log.Error("cleanup send_log failed", "err", err)
			break
		}
		sendTotal += n
		if n < int64(r.cfg.CleanupBatchLimit) || ctx.Err() != nil {
			break
		}
	}
	if sendTotal > 0 {
		r.cleanedSendLogs.WithLabelValues().Add(float64(sendTotal))
		r.log.Info("send_log cleanup done", "deleted", sendTotal, "before", before.Format(time.RFC3339))
	}

	alertBefore := time.Now().Add(-r.cfg.AlertRecordRetention)
	var alertTotal int64
	for {
		n, err := r.store.CleanupAlertRecordsBefore(ctx, alertBefore, r.cfg.CleanupBatchLimit)
		if err != nil {
			r.log.Error("cleanup alert_record failed", "err", err)
			break
		}
		alertTotal += n
		if n < int64(r.cfg.CleanupBatchLimit) || ctx.Err() != nil {
			break
		}
	}
	if alertTotal > 0 {
		r.cleanedAlertRecs.WithLabelValues().Add(float64(alertTotal))
		r.log.Info("alert_record cleanup done", "deleted", alertTotal, "before", alertBefore.Format(time.RFC3339))
	}
}
