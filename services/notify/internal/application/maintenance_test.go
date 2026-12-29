package application

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/obs"
)

type fakeMaintStore struct {
	expireCalls  atomic.Int32
	cleanupCalls atomic.Int32
}

func (f *fakeMaintStore) ExpireStale(context.Context, time.Time, time.Duration) (int64, error) {
	f.expireCalls.Add(1)
	return 1, nil
}
func (f *fakeMaintStore) CleanupSendLogsBefore(context.Context, time.Time, int) (int64, error) {
	f.cleanupCalls.Add(1)
	return 0, nil
}
func (f *fakeMaintStore) CleanupAlertRecordsBefore(context.Context, time.Time, int) (int64, error) {
	return 0, nil
}

func TestMaintenanceRunnerWaitGroupExitsCleanlyOnCancel(t *testing.T) {
	store := &fakeMaintStore{}
	r := NewMaintenanceRunner(store, MaintenanceConfig{
		ExpireInterval:       10 * time.Millisecond,
		CleanupInterval:      10 * time.Millisecond,
		AlertWindow:          time.Hour,
		SendLogRetention:     time.Hour,
		AlertRecordRetention: time.Hour,
		CleanupBatchLimit:    100,
	}, obs.NewLogger("test"), obs.NewMetrics())

	ctx, cancel := context.WithCancel(context.Background())
	r.Start(ctx)
	time.Sleep(35 * time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() {
		r.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("maintenance runner did not exit on cancel")
	}
	if store.expireCalls.Load() == 0 || store.cleanupCalls.Load() == 0 {
		t.Fatalf("expected maintenance loops to tick: expire=%d cleanup=%d",
			store.expireCalls.Load(), store.cleanupCalls.Load())
	}
}
