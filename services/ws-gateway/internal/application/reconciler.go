// 套餐复核器（B22，ADR-040）：周期性地对在线连接按 user_id 复核 user_vip 权益，
// 降级/封号后存量连接在下一复核周期内被降权（差频降档 + 摘除越权 kline 周期）或保持。
// 查询走 Redis 缓存批量 MGET（biz-service 写路径同步 user_vip:{id}，TTL 24h），避免逐连接打库。
package application

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

const reconcileBatchSize = 500

// UserVipReader 权益读取（repository.RedisUserVipStore 实现；接口定在消费方避免包环）。
type UserVipReader interface {
	// PlanType 返回用户套餐（free|vip1|vip2|vip3）；无缓存/格式非法返回 ("", false)。
	PlanType(ctx context.Context, uid string) (string, bool)
	// PlanTypesBatch 批量读取用户套餐（MGET 每批 500 键）；无缓存用户不在 map 中。
	PlanTypesBatch(ctx context.Context, uids []string) (map[string]string, error)
}

// EntitlementReconciler 在线连接权益复核器。
type EntitlementReconciler struct {
	store    UserVipReader
	hub      *Hub
	interval time.Duration
	log      *slog.Logger
}

func NewEntitlementReconciler(store UserVipReader, hub *Hub, interval time.Duration, log *slog.Logger) *EntitlementReconciler {
	return &EntitlementReconciler{store: store, hub: hub, interval: interval, log: log}
}

// Run 启动复核循环（ctx 取消即停）。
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

// reconcile 一次全量复核：批量查在线用户套餐并更新连接权益，同时自愈清理非 VIP 越权周期。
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
					c.Ent.Store(next) // 整值替换，writeLoop 下轮按新权益差频
					old = next
					updated++
				}
				// 对非 VIP 连接始终自愈清理越权周期（修复 TOCTOU：即使套餐已是 free，
				// 也不因 old.PlanType == planType 提前 continue 而遗留 kline@5m/60m）。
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

// dropOvertierKline 摘除当前权益不允许的 kline 周期（free 仅 kline@1m）。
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
