package application

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

const reconcileBatchSize = 500

// UserVipReader 用户权益读取端口（由 infrastructure.RedisUserVipStore 实现）。
type UserVipReader interface {
	// PlanType 返回用户套餐（free|vip1|vip2|vip3）；无缓存或格式非法返回 ("", false)。
	PlanType(ctx context.Context, uid string) (string, bool)
	// PlanTypesBatch 批量读取用户套餐（每批 500 键）；无缓存用户不出现在返回 map 中。
	PlanTypesBatch(ctx context.Context, uids []string) (map[string]string, error)
}

// EntitlementReconciler 在线连接套餐权益周期复核器（见 docs/architecture/07-adr.md）：
// 批量查询 Redis 缓存同步在线连接差频与 K 线周期权限，并对非 VIP 连接自愈清理越权周期。
type EntitlementReconciler struct {
	store    UserVipReader
	hub      *Hub
	interval time.Duration
	log      *slog.Logger
}

// NewEntitlementReconciler 创建在线连接权益复核器。
func NewEntitlementReconciler(store UserVipReader, hub *Hub, interval time.Duration, log *slog.Logger) *EntitlementReconciler {
	return &EntitlementReconciler{store: store, hub: hub, interval: interval, log: log}
}

// Run 启动周期复核循环，ctx 取消时立即返回。
func (r *EntitlementReconciler) Run(ctx context.Context) {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.reconcile(ctx)
		}
	}
}

func (r *EntitlementReconciler) reconcile(ctx context.Context) {
	updated := 0
	users := r.hub.UserIDs()
	for start := 0; start < len(users); start += reconcileBatchSize {
		select {
		case <-ctx.Done():
			return
		default:
		}
		end := start + reconcileBatchSize
		if end > len(users) {
			end = len(users)
		}
		chunk := users[start:end]
		plans, err := r.store.PlanTypesBatch(ctx, chunk)
		if err != nil && r.log != nil {
			r.log.Warn("entitlement batch lookup failed", "err", err)
		}
		for _, uid := range chunk {
			select {
			case <-ctx.Done():
				return
			default:
			}
			planType, ok := plans[uid]
			for _, c := range r.hub.UserConns(uid) {
				old := c.Ent.Load()
				if ok && (old == nil || old.PlanType != planType) {
					next := domain.NewEntitlement(planType)
					c.Ent.Store(next)
					old = next
					updated++
				}
				if old == nil || !old.IsVip() {
					c.dropOvertierKline(old)
				}
			}
		}
	}
	if updated > 0 && r.log != nil {
		r.log.Info("entitlement reconciled", "conns_updated", updated, "interval", r.interval.String())
	}
}

func (c *Conn) dropOvertierKline(ent *domain.Entitlement) {
	if c.KlineSubs == nil {
		return
	}
	if ent == nil {
		ent = domain.NewEntitlement(domain.PlanFree)
	}
	var drop []string
	for _, p := range c.KlineSubs.Periods() {
		if n, err := strconv.Atoi(p); err == nil && !ent.KlineAllowed(int32(n)) {
			drop = append(drop, p)
		}
	}
	if len(drop) > 0 {
		c.KlineSubs.Remove(drop...)
	}
}
