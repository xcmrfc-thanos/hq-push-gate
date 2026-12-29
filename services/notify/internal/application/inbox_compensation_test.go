package application

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

type atomicOnceStore struct {
	rule         *RuleRow
	inserted     int64
	failLeft     int
	committed    bool
	atomicCalls  int
	disableCalls int
	plainInsert  int
	markedSent   []string
}

func (s *atomicOnceStore) RuleByID(context.Context, string) (*RuleRow, error) { return s.rule, nil }
func (s *atomicOnceStore) DisableOnceRule(context.Context, string) error {
	s.disableCalls++
	return nil
}
func (s *atomicOnceStore) InsertAlertRecords(context.Context, []*domain.AlertRecord) (int64, error) {
	s.plainInsert++
	return s.inserted, nil
}
func (s *atomicOnceStore) InsertAlertRecordsAndDisableOnce(_ context.Context, _ []*domain.AlertRecord, _ string) (int64, error) {
	s.atomicCalls++
	if s.failLeft > 0 {
		s.failLeft--
		return 0, errors.New("transient pg tx error")
	}
	if s.committed {
		return 0, nil
	}
	s.committed = true
	return s.inserted, nil
}
func (s *atomicOnceStore) MarkSent(_ context.Context, ids []string) error {
	s.markedSent = append(s.markedSent, ids...)
	return nil
}

func TestInboxOnceUsesAtomicTransactionalInsertAndRetriesCleanly(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000006"
	evt := testEvent("evt-atomic", ruleID)
	store := &atomicOnceStore{
		rule:     &RuleRow{ID: ruleID, UserID: "u-atomic", Once: true},
		inserted: 1,
		failLeft: 1,
	}
	svc := NewInboxService(store, &fakeRoute{gw: "ws-a", slots: []uint32{1, 3, 5}}, &fakePublisher{}, slog.Default(), obs.NewMetrics(), 72*time.Hour)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string, string) { channelCalls++ })

	// 首次事务失败回滚：不触发外部渠道，返回错误供上游重试。
	if err := svc.HandleAlertEvent(context.Background(), evt); err == nil {
		t.Fatal("first attempt must propagate transient tx error")
	}
	if channelCalls != 0 || store.atomicCalls != 1 {
		t.Fatalf("after tx failure: ch=%d atomic=%d", channelCalls, store.atomicCalls)
	}

	// 重试事务成功：触发外部渠道并标记 SENT。
	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("atomic retry failed: %v", err)
	}
	if store.atomicCalls != 2 || store.plainInsert != 0 || store.disableCalls != 0 || channelCalls != 1 || len(store.markedSent) != 1 {
		t.Fatalf("atomic once mismatch: atomic=%d plain=%d disable=%d ch=%d sent=%d",
			store.atomicCalls, store.plainInsert, store.disableCalls, channelCalls, len(store.markedSent))
	}

	// 重复事件：幂等不重复触发外部渠道。
	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("duplicate event failed: %v", err)
	}
	if channelCalls != 1 {
		t.Fatalf("duplicate must not resend external channel, got %d", channelCalls)
	}
}
