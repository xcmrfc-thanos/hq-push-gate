package application

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/notify/internal/domain"
)

// Store 告警收件箱持久化接口（由 PostgreSQL 仓储实现）。
type Store interface {
	RuleByID(ctx context.Context, id string) (*RuleRow, error)
	DisableOnceRule(ctx context.Context, id string) error
	InsertAlertRecords(ctx context.Context, records []*domain.AlertRecord) (int64, error)
	MarkSent(ctx context.Context, deliveryIDs []string) error
}

type onceTransactionalStore interface {
	InsertAlertRecordsAndDisableOnce(ctx context.Context, records []*domain.AlertRecord, ruleID string) (int64, error)
}

// RuleRow 规则查询投影（隔离仓储实现类型）。
type RuleRow struct {
	ID              string
	UserID          string
	Market          string
	Symbol          string
	ChannelPrefer   string
	EndpointIDsJSON string
	Once            bool
}

// RouteIndex 告警在线投递路由接口（由 Redis 仓储实现）。
type RouteIndex interface {
	GatewayOfUser(ctx context.Context, userID string) (string, error)
	SlotsOfGateway(ctx context.Context, gatewayID string) ([]uint32, error)
}

// Publisher ws_push 消息生产接口（按槽位分区键发布）。
type Publisher interface {
	PublishAlert(ctx context.Context, gatewayID string, slot uint32, d *hqv1.AlertDelivery) error
}

// DeliverHook 告警首次幂等落库后的外部渠道投递回调。
type DeliverHook func(ctx context.Context, d *hqv1.AlertDelivery, ruleID, prefer, endpointIDsJSON string)

// InboxService 告警收件箱用例：幂等落库、一次性规则停用、在线 WS 路由投递与状态推进。
type InboxService struct {
	store     Store
	route     RouteIndex
	pub       Publisher
	log       *slog.Logger
	window    time.Duration
	delivered *prometheus.CounterVec
	offline   *prometheus.CounterVec
	onDeliver DeliverHook

	pendingMu   sync.Mutex
	pendingOnce map[string]bool
}

// NewInboxService 创建告警收件箱用例服务。
func NewInboxService(store Store, route RouteIndex, pub Publisher, log *slog.Logger, m *obs.Metrics, window time.Duration) *InboxService {
	return &InboxService{
		store: store, route: route, pub: pub, log: log, window: window,
		delivered: m.Counter("notify_alert_delivered_total", "成功路由到 ws_push 的投递数", "gateway"),
		offline:   m.Counter("notify_alert_offline_total", "用户离线、仅落库等待补拉的投递数"),
	}
}

// SetDeliverHook 注册首次入库后的外部渠道投递钩子（通常接入 Dispatcher.DispatchAsync）。
func (s *InboxService) SetDeliverHook(fn DeliverHook) {
	s.onDeliver = fn
}

// HandleAlertEvent 处理单条 alert_event：
// 幂等落库 PENDING -> 处理 once 规则停用 -> 触发外部渠道 -> 路由在线用户并推进 SENT。
func (s *InboxService) HandleAlertEvent(ctx context.Context, evt *hqv1.AlertEvent) error {
	rule, err := s.store.RuleByID(ctx, evt.RuleId)
	if err != nil {
		return fmt.Errorf("query rule %s: %w", evt.RuleId, err)
	}
	if rule == nil {
		s.log.Warn("alert event for missing rule", "rule_id", evt.RuleId, "event_id", evt.EventId)
		return nil
	}
	records := []*domain.AlertRecord{{
		DeliveryID: contract.DeliveryID(evt.EventId, rule.UserID),
		EventID:    evt.EventId,
		RuleID:     evt.RuleId,
		UserID:     rule.UserID,
		Market:     evt.Market.String(),
		Symbol:     evt.Symbol,
		Title:      evt.Title,
		TriggerAt:  time.UnixMilli(evt.TriggerTs),
		Status:     domain.StatusPending,
	}}
	deliveryID := records[0].DeliveryID
	var inserted int64
	onceHandled := false
	if rule.Once {
		if txStore, ok := s.store.(onceTransactionalStore); ok {
			inserted, err = txStore.InsertAlertRecordsAndDisableOnce(ctx, records, evt.RuleId)
			onceHandled = true
		} else {
			inserted, err = s.store.InsertAlertRecords(ctx, records)
		}
	} else {
		inserted, err = s.store.InsertAlertRecords(ctx, records)
	}
	if err != nil {
		return fmt.Errorf("inbox insert: %w", err)
	}

	traceID := evt.GetTraceId()
	if traceID == "" {
		traceID = obs.TraceFromCtx(ctx)
	}
	if traceID != "" && obs.TraceFromCtx(ctx) == "" {
		ctx = obs.WithTrace(ctx, traceID)
	}
	delivery := &hqv1.AlertDelivery{
		DeliveryId: deliveryID,
		EventId:    evt.EventId,
		UserId:     rule.UserID,
		Market:     evt.Market,
		Symbol:     evt.Symbol,
		Title:      evt.Title,
		DetailJson: evt.DetailJson,
		TriggerTs:  evt.TriggerTs,
		TraceId:    traceID,
	}

	needExternal := inserted > 0
	if !needExternal && !onceHandled && s.hasPendingOnce(deliveryID) {
		if rule.Once {
			if derr := s.store.DisableOnceRule(ctx, evt.RuleId); derr != nil {
				return fmt.Errorf("disable once rule %s: %w", evt.RuleId, derr)
			}
		}
		s.clearPendingOnce(deliveryID)
		needExternal = true
	} else if needExternal && rule.Once && !onceHandled {
		if derr := s.store.DisableOnceRule(ctx, evt.RuleId); derr != nil {
			s.markPendingOnce(deliveryID)
			return fmt.Errorf("disable once rule %s: %w", evt.RuleId, derr)
		}
		s.clearPendingOnce(deliveryID)
	} else if needExternal {
		s.clearPendingOnce(deliveryID)
	}

	if needExternal && s.onDeliver != nil {
		s.onDeliver(ctx, delivery, evt.RuleId, rule.ChannelPrefer, rule.EndpointIDsJSON)
	}
	delivered, err := s.deliverOne(ctx, delivery)
	if err != nil {
		return err
	}
	if delivered {
		return s.store.MarkSent(ctx, []string{delivery.DeliveryId})
	}
	return nil
}

func (s *InboxService) markPendingOnce(deliveryID string) {
	if deliveryID == "" {
		return
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if s.pendingOnce == nil {
		s.pendingOnce = make(map[string]bool)
	}
	s.pendingOnce[deliveryID] = true
}

func (s *InboxService) hasPendingOnce(deliveryID string) bool {
	if deliveryID == "" {
		return false
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	return s.pendingOnce[deliveryID]
}

func (s *InboxService) clearPendingOnce(deliveryID string) {
	if deliveryID == "" {
		return
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	delete(s.pendingOnce, deliveryID)
}

func (s *InboxService) deliverOne(ctx context.Context, d *hqv1.AlertDelivery) (bool, error) {
	gw, err := s.route.GatewayOfUser(ctx, d.UserId)
	if err != nil {
		return false, fmt.Errorf("route lookup user %s: %w", d.UserId, err)
	}
	if gw == "" {
		s.offline.WithLabelValues().Inc()
		return false, nil
	}
	slots, err := s.route.SlotsOfGateway(ctx, gw)
	if err != nil {
		return false, fmt.Errorf("route slots %s: %w", gw, err)
	}
	if len(slots) == 0 {
		s.offline.WithLabelValues().Inc()
		return false, nil
	}
	if err := s.pub.PublishAlert(ctx, gw, slots[0], d); err != nil {
		return false, fmt.Errorf("publish ws_push: %w", err)
	}
	s.delivered.WithLabelValues(gw).Inc()
	return true, nil
}
