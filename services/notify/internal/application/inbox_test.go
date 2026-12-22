package application

import (
	"context"
	"log/slog"
	"testing"
	"time"

	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"

	"github.com/hqpush/gate/packages/contract"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

type fakeStore struct {
	rule       *RuleRow
	inserted   []*domain.AlertRecord
	markedSent []string
	insertRows int64 // 0 表示使用 len(rs)；显式设置 -1 强制 0 条新插入（重复事件）
}

func (f *fakeStore) RuleByID(context.Context, string) (*RuleRow, error) { return f.rule, nil }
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

func TestInboxOnlineUserDelivered(t *testing.T) {
	store := &fakeStore{rule: &RuleRow{ID: "01900000-0000-7000-8000-000000000005", UserID: "01900000-0000-7000-8000-000000000042"}}
	route := &fakeRoute{gw: "ws-a", slots: []uint32{3}}
	pub := &fakePublisher{}
	svc := newTestInbox(store, route, pub)

	if err := svc.HandleAlertEvent(context.Background(), testEvent("r01900000-0000-7000-8000-000000000005-v1-w100", "01900000-0000-7000-8000-000000000005")); err != nil {
		t.Fatal(err)
	}
	if len(store.inserted) != 1 {
		t.Fatalf("want 1 record inserted, got %d", len(store.inserted))
	}
	if want := contract.DeliveryID("r01900000-0000-7000-8000-000000000005-v1-w100", "01900000-0000-7000-8000-000000000042"); store.inserted[0].DeliveryID != want {
		t.Fatalf("delivery_id mismatch: got %s want %s", store.inserted[0].DeliveryID, want)
	}
	if pub.published != 1 {
		t.Fatalf("want 1 published, got %d", pub.published)
	}
	if len(store.markedSent) != 1 {
		t.Fatal("delivered alert should be marked SENT")
	}
}

func TestInboxOfflineUserStaysPending(t *testing.T) {
	store := &fakeStore{rule: &RuleRow{ID: "01900000-0000-7000-8000-000000000005", UserID: "01900000-0000-7000-8000-000000000042"}}
	route := &fakeRoute{gw: "", slots: nil} // 不在线
	pub := &fakePublisher{}
	svc := newTestInbox(store, route, pub)

	if err := svc.HandleAlertEvent(context.Background(), testEvent("r01900000-0000-7000-8000-000000000005-v1-w100", "01900000-0000-7000-8000-000000000005")); err != nil {
		t.Fatal(err)
	}
	if len(store.inserted) != 1 {
		t.Fatal("offline user should still be persisted (PENDING)")
	}
	if pub.published != 0 {
		t.Fatal("offline user should not be pushed")
	}
	if len(store.markedSent) != 0 {
		t.Fatal("offline delivery must stay PENDING for 补拉")
	}
}

func TestInboxGatewayWithoutSlotsStaysPending(t *testing.T) {
	store := &fakeStore{rule: &RuleRow{ID: "01900000-0000-7000-8000-000000000005", UserID: "01900000-0000-7000-8000-000000000042"}}
	route := &fakeRoute{gw: "ws-a", slots: nil} // 实例无租约槽位
	pub := &fakePublisher{}
	svc := newTestInbox(store, route, pub)

	if err := svc.HandleAlertEvent(context.Background(), testEvent("r01900000-0000-7000-8000-000000000005-v1-w100", "01900000-0000-7000-8000-000000000005")); err != nil {
		t.Fatal(err)
	}
	if pub.published != 0 || len(store.markedSent) != 0 {
		t.Fatal("no slot should mean no publish and stay PENDING")
	}
}

func TestInboxDuplicateSkipsChannelButStillRetriesWS(t *testing.T) {
	store := &fakeStore{rule: &RuleRow{ID: "01900000-0000-7000-8000-000000000005", UserID: "01900000-0000-7000-8000-000000000042"}, insertRows: -1}
	route := &fakeRoute{gw: "ws-a", slots: []uint32{3}}
	pub := &fakePublisher{}
	svc := newTestInbox(store, route, pub)
	channelCalls := 0
	svc.SetDeliverHook(func(context.Context, *hqv1.AlertDelivery, string, string) { channelCalls++ })

	if err := svc.HandleAlertEvent(context.Background(), testEvent("r01900000-0000-7000-8000-000000000005-v1-w100", "01900000-0000-7000-8000-000000000005")); err != nil {
		t.Fatal(err)
	}
	if channelCalls != 0 {
		t.Fatalf("duplicate event must not re-send external channels, got %d", channelCalls)
	}
	if pub.published != 1 || len(store.markedSent) != 1 {
		t.Fatal("duplicate retry should still be safe to retry WS routing and mark SENT")
	}
}

func TestInboxMissingRuleSkips(t *testing.T) {
	store := &fakeStore{rule: nil}
	svc := newTestInbox(store, &fakeRoute{}, &fakePublisher{})

	if err := svc.HandleAlertEvent(context.Background(), testEvent("r01900000-0000-7000-8000-000000000099-v1-w100", "01900000-0000-7000-8000-000000000099")); err != nil {
		t.Fatal(err)
	}
	if len(store.inserted) != 0 {
		t.Fatal("missing rule should skip delivery")
	}
}

func TestInboxPassesRuleEndpointIDsToDeliverHook(t *testing.T) {
	store := &fakeStore{rule: &RuleRow{
		ID: "r-1", UserID: "u-1", ChannelPrefer: "webhook",
		EndpointIDsJSON: `["ep-1","ep-2"]`,
	}}
	svc := newTestInbox(store, &fakeRoute{}, &fakePublisher{})
	var gotPrefer, gotEndpoints string
	calls := 0
	svc.SetDeliverHookWithEndpoints(func(_ context.Context, _ *hqv1.AlertDelivery, _ string, prefer, endpoints string) {
		calls++
		gotPrefer, gotEndpoints = prefer, endpoints
	})
	if err := svc.HandleAlertEvent(context.Background(), testEvent("evt-ep", "r-1")); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || gotPrefer != "webhook" || gotEndpoints != `["ep-1","ep-2"]` {
		t.Fatalf("hook got calls=%d prefer=%q endpoints=%q", calls, gotPrefer, gotEndpoints)
	}
}
