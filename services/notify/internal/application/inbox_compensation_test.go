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
	svc := NewInboxService(store, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, &fakePublisher{}, slog.Default(), obs.NewMetrics(), 72*time.Hour)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string, string) { channelCalls++ })

	if err := svc.HandleAlertEvent(context.Background(), evt); err == nil {
		t.Fatal("first attempt must propagate transient disable error")
	}
	if channelCalls != 0 || len(store.disabled) != 0 || store.disableCalls != 1 {
		t.Fatalf("after first failure: channel=%d disabled=%v disableCalls=%d", channelCalls, store.disabled, store.disableCalls)
	}

	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("retry should succeed, got %v", err)
	}
	if channelCalls != 1 || len(store.disabled) != 1 || store.disableCalls != 2 {
		t.Fatalf("retry compensation mismatch: ch=%d disabled=%v calls=%d", channelCalls, store.disabled, store.disableCalls)
	}

	if err := svc.HandleAlertEvent(context.Background(), evt); err != nil {
		t.Fatalf("third duplicate should succeed, got %v", err)
	}
	if channelCalls != 1 || store.disableCalls != 2 {
		t.Fatalf("duplicate after success must not resend/disable: ch=%d calls=%d", channelCalls, store.disableCalls)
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
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string, string) { channelCalls++ })

	if err := svc.HandleAlertEvent(context.Background(), testEvent("evt-atomic", ruleID)); err != nil {
		t.Fatalf("atomic handle failed: %v", err)
	}
	if store.atomicCalls != 1 || store.plainInsert != 0 || store.disableCalls != 0 || channelCalls != 1 || len(store.markedSent) != 1 {
		t.Fatalf("atomic once mismatch: atomic=%d plain=%d disable=%d ch=%d sent=%d",
			store.atomicCalls, store.plainInsert, store.disableCalls, channelCalls, len(store.markedSent))
	}
}
