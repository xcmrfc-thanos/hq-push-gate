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

type transientOnceStore struct {
	rule            *RuleRow
	insertedOnce    bool
	disableFailures int
	disableCalls    int
	disabled        []string
	markedSent      []string
}

func (s *transientOnceStore) RuleByID(context.Context, string) (*RuleRow, error) { return s.rule, nil }
func (s *transientOnceStore) DisableOnceRule(_ context.Context, id string) error {
	s.disableCalls++
	if s.disableFailures > 0 {
		s.disableFailures--
		return errors.New("transient pg error")
	}
	s.disabled = append(s.disabled, id)
	return nil
}
func (s *transientOnceStore) InsertAlertRecords(context.Context, []*domain.AlertRecord) (int64, error) {
	if s.insertedOnce {
		return 0, nil
	}
	s.insertedOnce = true
	return 1, nil
}
func (s *transientOnceStore) MarkSent(_ context.Context, ids []string) error {
	s.markedSent = append(s.markedSent, ids...)
	return nil
}

func TestInboxOnceDisableTransientFailureRetryStillDeliversExternalAndDisables(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000005"
	evt := testEvent("evt-once-retry", ruleID)
	store := &transientOnceStore{
		rule:            &RuleRow{ID: ruleID, UserID: "01900000-0000-7000-8000-000000000042", Once: true},
		disableFailures: 1,
	}
	pub := &fakePublisher{}
	svc := NewInboxService(store, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, pub, slog.Default(), obs.NewMetrics(), 72*time.Hour)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string) { channelCalls++ })

	// 第一次：落库成功但 DisableOnceRule 瞬时失败 -> 返回错误供重试，通知尚未发送
	if err := svc.HandleAlertEvent(context.Background(), evt); err == nil {
		t.Fatal("first attempt must propagate transient disable error")
	}
	if channelCalls != 0 || len(store.disabled) != 0 || store.disableCalls != 1 {
		t.Fatalf("after first failure: channel=%d disabled=%v disableCalls=%d",
			channelCalls, store.disabled, store.disableCalls)
	}

	// 第二次：重复插入返回 0，但必须补偿停用并补发外发通知（不因 inserted==0 永久丢失）
	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("retry should succeed, got %v", err)
	}
	if channelCalls != 1 {
		t.Fatalf("external channel notification must be delivered once on retry, got %d", channelCalls)
	}
	if len(store.disabled) != 1 || store.disabled[0] != ruleID {
		t.Fatalf("once rule should be disabled on retry, got %v", store.disabled)
	}
	if store.disableCalls != 2 {
		t.Fatalf("disable calls = %d, want 2", store.disableCalls)
	}

	// 第三次：补偿已完成，重复事件不再触发外发通知或重复停用
	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("third duplicate should succeed, got %v", err)
	}
	if channelCalls != 1 || store.disableCalls != 2 {
		t.Fatalf("duplicate after success must not resend/disable: channel=%d disableCalls=%d",
			channelCalls, store.disableCalls)
	}
}

type atomicOnceStore struct {
	rule         *RuleRow
	inserted     int64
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
	return s.inserted, nil
}
func (s *atomicOnceStore) MarkSent(_ context.Context, ids []string) error {
	s.markedSent = append(s.markedSent, ids...)
	return nil
}

func TestInboxOnceUsesAtomicTransactionalInsertAndKeepsHook(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000006"
	store := &atomicOnceStore{
		rule:     &RuleRow{ID: ruleID, UserID: "u-atomic", Once: true},
		inserted: 1,
	}
	svc := NewInboxService(store, &fakeRoute{gw: "ws-a", slots: []uint32{1}}, &fakePublisher{}, slog.Default(), obs.NewMetrics(), 72*time.Hour)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string) { channelCalls++ })

	if err := svc.HandleAlertEvent(context.Background(), testEvent("evt-atomic", ruleID)); err != nil {
		t.Fatalf("atomic handle failed: %v", err)
	}
	if store.atomicCalls != 1 || store.plainInsert != 0 || store.disableCalls != 0 {
		t.Fatalf("expected atomic insert+disable only: atomic=%d plain=%d disable=%d",
			store.atomicCalls, store.plainInsert, store.disableCalls)
	}
	if channelCalls != 1 {
		t.Fatalf("channel notifications = %d, want 1", channelCalls)
	}
	if len(store.markedSent) != 1 {
		t.Fatalf("should mark SENT after WS delivery, got %v", store.markedSent)
	}
}

func TestInboxUsesRuleOnceWithoutDuplicateQuery(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000007"
	store := &fakeStore{
		rule:    &RuleRow{ID: ruleID, UserID: "u-once", Once: true},
		onceErr: errors.New("RuleOnce must not be called anymore"),
	}
	svc := NewInboxService(store, &fakeRoute{gw: "ws-a", slots: []uint32{1}}, &fakePublisher{}, slog.Default(), obs.NewMetrics(), 72*time.Hour)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string) { channelCalls++ })

	if err := svc.HandleAlertEvent(context.Background(), testEvent("evt-no-dup-query", ruleID)); err != nil {
		t.Fatalf("RuleByID Once should eliminate RuleOnce query, got err: %v", err)
	}
	if store.onceCalls != 0 {
		t.Fatalf("RuleOnce called %d times, want 0", store.onceCalls)
	}
	if len(store.disabled) != 1 || channelCalls != 1 {
		t.Fatalf("once rule disable=%v channelCalls=%d", store.disabled, channelCalls)
	}
}
