package application

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

type fakeStore struct {
	rule       *RuleRow
	inserted   []*domain.AlertRecord
	markedSent []string
	disabled   []string
	disableErr error
	insertRows int64
}

func (f *fakeStore) RuleByID(context.Context, string) (*RuleRow, error) { return f.rule, nil }
func (f *fakeStore) DisableOnceRule(_ context.Context, id string) error {
	if f.disableErr != nil {
		return f.disableErr
	}
	f.disabled = append(f.disabled, id)
	if f.rule != nil && f.rule.ID == id {
		f.rule.Once = false
	}
	return nil
}
func (f *fakeStore) InsertAlertRecords(_ context.Context, rs []*domain.AlertRecord) (int64, error) {
	f.inserted = append(f.inserted, rs...)
	if f.insertRows == -1 {
		return 0, nil
	}
	if f.insertRows > 0 {
		return f.insertRows, nil
	}
	return int64(len(rs)), nil
}
func (f *fakeStore) MarkSent(_ context.Context, ids []string) error {
	f.markedSent = append(f.markedSent, ids...)
	return nil
}

type fakeRoute struct {
	gw    string
	slots []uint32
}

func (f *fakeRoute) GatewayOfUser(context.Context, string) (string, error) { return f.gw, nil }
func (f *fakeRoute) SlotsOfGateway(context.Context, string) ([]uint32, error) {
	return f.slots, nil
}

type fakePublisher struct{ published int }

func (f *fakePublisher) PublishAlert(context.Context, string, uint32, *hqv1.AlertDelivery) error {
	f.published++
	return nil
}

func newTestInbox(store *fakeStore, route *fakeRoute, pub *fakePublisher) *InboxService {
	return NewInboxService(store, route, pub, slog.Default(), obs.NewMetrics(), 72*time.Hour)
}

func testEvent(id, ruleID string) *hqv1.AlertEvent {
	return &hqv1.AlertEvent{EventId: id, RuleId: ruleID, TriggerTs: time.Now().UnixMilli()}
}

func TestInboxOnlineAndOfflineDelivery(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000005"
	userID := "01900000-0000-7000-8000-000000000042"
	evtID := "r" + ruleID + "-v1-w100"

	store := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID}}
	pub := &fakePublisher{}
	svc := newTestInbox(store, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, pub)
	if err := svc.HandleAlertEvent(context.Background(), testEvent(evtID, ruleID)); err != nil {
		t.Fatal(err)
	}
	if len(store.inserted) != 1 || store.inserted[0].DeliveryID != contract.DeliveryID(evtID, userID) ||
		pub.published != 1 || len(store.markedSent) != 1 {
		t.Fatalf("online delivery mismatch: inserted=%d pub=%d sent=%d", len(store.inserted), pub.published, len(store.markedSent))
	}

	// 离线与无槽位均保持 PENDING
	for _, route := range []*fakeRoute{{gw: ""}, {gw: "ws-a", slots: nil}} {
		st := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID}}
		p := &fakePublisher{}
		if err := newTestInbox(st, route, p).HandleAlertEvent(context.Background(), testEvent(evtID, ruleID)); err != nil {
			t.Fatal(err)
		}
		if len(st.inserted) != 1 || p.published != 0 || len(st.markedSent) != 0 {
			t.Fatalf("offline/noslot should remain pending: %+v", route)
		}
	}
}

func TestInboxDuplicateMissingRuleAndEndpointHook(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000005"
	userID := "01900000-0000-7000-8000-000000000042"

	store := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID}, insertRows: -1}
	pub := &fakePublisher{}
	svc := newTestInbox(store, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, pub)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string, string) { channelCalls++ })
	if err := svc.HandleAlertEvent(context.Background(), testEvent("evt-dup", ruleID)); err != nil {
		t.Fatal(err)
	}
	if channelCalls != 0 || pub.published != 1 || len(store.markedSent) != 1 {
		t.Fatalf("duplicate must skip external channel but retry WS: ch=%d pub=%d sent=%d", channelCalls, pub.published, len(store.markedSent))
	}

	missingStore := &fakeStore{rule: nil}
	if err := newTestInbox(missingStore, &fakeRoute{}, &fakePublisher{}).HandleAlertEvent(context.Background(), testEvent("evt-miss", ruleID)); err != nil {
		t.Fatal(err)
	}
	if len(missingStore.inserted) != 0 {
		t.Fatal("missing rule should skip delivery")
	}

	epStore := &fakeStore{rule: &RuleRow{
		ID: "r-1", UserID: "u-1", ChannelPrefer: "webhook", EndpointIDsJSON: `["ep-1","ep-2"]`,
	}}
	epSvc := newTestInbox(epStore, &fakeRoute{}, &fakePublisher{})
	var gotPrefer, gotEndpoints string
	calls := 0
	epSvc.SetDeliverHook(func(_ context.Context, _ *hqv1.AlertDelivery, _ string, prefer, endpoints string) {
		calls++
		gotPrefer, gotEndpoints = prefer, endpoints
	})
	if err := epSvc.HandleAlertEvent(context.Background(), testEvent("evt-ep", "r-1")); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotPrefer != "webhook" || gotEndpoints != `["ep-1","ep-2"]` {
		t.Fatalf("hook got calls=%d prefer=%q endpoints=%q", calls, gotPrefer, gotEndpoints)
	}
}

func TestInboxOnceRuleLifecycle(t *testing.T) {
	ruleID := "01900000-0000-7000-8000-000000000005"
	userID := "01900000-0000-7000-8000-000000000042"

	store := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID, Once: true}}
	pub := &fakePublisher{}
	if err := newTestInbox(store, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, pub).HandleAlertEvent(context.Background(), testEvent("evt-1", ruleID)); err != nil {
		t.Fatal(err)
	}
	if len(store.disabled) != 1 || store.disabled[0] != ruleID || pub.published != 1 {
		t.Fatalf("once rule disable/deliver mismatch: disabled=%v pub=%d", store.disabled, pub.published)
	}

	dupStore := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID, Once: true}, insertRows: -1}
	if err := newTestInbox(dupStore, &fakeRoute{gw: "ws-a", slots: []uint32{3}}, &fakePublisher{}).HandleAlertEvent(context.Background(), testEvent("evt-1", ruleID)); err != nil {
		t.Fatal(err)
	}
	if len(dupStore.disabled) != 0 {
		t.Fatalf("duplicate event must not disable again: %v", dupStore.disabled)
	}

	errStore := &fakeStore{rule: &RuleRow{ID: ruleID, UserID: userID, Once: true}, disableErr: context.DeadlineExceeded}
	if err := newTestInbox(errStore, &fakeRoute{}, &fakePublisher{}).HandleAlertEvent(context.Background(), testEvent("evt-2", ruleID)); err == nil {
		t.Fatal("once disable failure must propagate")
	}
}
