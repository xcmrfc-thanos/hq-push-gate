package application

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

// LeaseRecord 槽位租约（带版本与 fencing token，docs/07 §5.2）。
type LeaseRecord struct {
	GatewayID    string `json:"gateway_id"`
	Version      int64  `json:"version"`
	FencingToken int64  `json:"fencing_token"`
}

// leaseScript 原子租约操作：
// KEYS[1]=gwslease:{slot}
// ARGV: gateway_id, ttl_ms, new_record_json, expected_fencing_token
// 返回: 1=acquired(原本空闲) 2=renewed(本实例持有且 fencing 匹配) 0=held/失配
var leaseScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur == false then
  redis.call('SET', KEYS[1], ARGV[3], 'PX', tonumber(ARGV[2]))
  return 1
end
local rec = cjson.decode(cur)
if rec["gateway_id"] == ARGV[1] and rec["fencing_token"] == tonumber(ARGV[4]) then
  redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[2]))
  return 2
end
return 0
`)

// releaseLeaseScript 原子释放：仅当租约仍属于本实例且 fencing_token 匹配才 DEL，
// 避免误删继任者租约。
var releaseLeaseScript = redis.NewScript(`
local cur = redis.call('GET', KEYS[1])
if cur then
  local rec = cjson.decode(cur)
  if rec["gateway_id"] == ARGV[1] and rec["fencing_token"] == tonumber(ARGV[2]) then
    return redis.call('DEL', KEYS[1])
  end
end
return 0
`)

// LeaseManager 管理本实例的槽位租约：acquire/renew/lose 生命周期，
// 状态变化通过回调驱动分区消费的启停（禁止动态创建 Topic，仅槽位迁移）。
// 候选槽位可以是全部 64 槽，maxHeld 限制单实例最多持有的槽位数，
// 让多副本启动时自然分摊槽位而不是首个实例独占全部。
type LeaseManager struct {
	r         *redis.Client
	gatewayID string
	slots     []uint32
	maxHeld   int
	ttl       time.Duration

	OnAcquire func(ctx context.Context, slot uint32)
	OnLose    func(ctx context.Context, slot uint32)

	log     *slog.Logger
	mu      sync.Mutex
	held    map[uint32]LeaseRecord
	ver     int64
	fencing int64
}

func NewLeaseManager(r *redis.Client, gatewayID string, slots []uint32, ttl time.Duration, maxHeld int, log *slog.Logger) *LeaseManager {
	if maxHeld <= 0 {
		maxHeld = 4
	}
	base := time.Now().UnixMilli() // 毫秒级基数：在 cjson double 精度内精确表示且跨实例单调
	return &LeaseManager{
		r: r, gatewayID: gatewayID, slots: slots, maxHeld: maxHeld, ttl: ttl, log: log,
		held: make(map[uint32]LeaseRecord), ver: base, fencing: base,
	}
}

// Run 周期续租，阻塞直到 ctx 取消。首次调用立即执行一轮。
func (m *LeaseManager) Run(ctx context.Context, renew time.Duration) {
	m.tick(ctx)
	ticker := time.NewTicker(renew)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			m.releaseAll(rctx)
			cancel()
			return
		case <-ticker.C:
			m.tick(ctx)
		}
	}
}

func (m *LeaseManager) tick(ctx context.Context) {
	for _, slot := range m.slots {
		m.mu.Lock()
		rec, isHeld := m.held[slot]
		heldCount := len(m.held)
		m.mu.Unlock()
		if !isHeld && heldCount >= m.maxHeld {
			continue // 本实例已达槽位上限，留给其他副本认领
		}

		candidate := rec
		if !isHeld {
			// 每次新获租约递增 version 与 fencing_token
			m.mu.Lock()
			m.ver++
			m.fencing++
			candidate = LeaseRecord{GatewayID: m.gatewayID, Version: m.ver, FencingToken: m.fencing}
			m.mu.Unlock()
		}
		key := contract.RedisSlotLeasePfx + itoa64(int64(slot))
		val, _ := json.Marshal(candidate)
		res, err := leaseScript.Run(ctx, m.r, []string{key},
			m.gatewayID, m.ttl.Milliseconds(), string(val), itoa64(candidate.FencingToken)).Int()
		if err != nil {
			m.log.Error("lease script failed", "slot", slot, "err", err)
			continue
		}
		setKey := contract.RedisGwSlotsPfx + m.gatewayID
		switch res {
		case 1: // 新获得
			m.mu.Lock()
			m.held[slot] = candidate
			m.mu.Unlock()
			m.log.Info("slot lease acquired", "slot", slot, "version", candidate.Version, "fencing", candidate.FencingToken)
			m.ensureSlotRegistered(ctx, setKey, slot)
			if m.OnAcquire != nil {
				m.OnAcquire(ctx, slot)
			}
		case 2: // 续期（gateway_id + fencing 校验通过）
			wasHeld := false
			m.mu.Lock()
			if cur, ok := m.held[slot]; !ok || cur.FencingToken != candidate.FencingToken {
				m.held[slot] = candidate
				wasHeld = true
			}
			m.mu.Unlock()
			// 每次续租都确认 gwidslots:{gatewayId} 包含本槽位：Redis 集合被驱逐或
			// 首次 SAdd 失败后，下一次续租可自动自愈重建索引。
			m.ensureSlotRegistered(ctx, setKey, slot)
			if wasHeld {
				if m.OnAcquire != nil {
					m.OnAcquire(ctx, slot)
				}
			}
		default: // 他实例持有 / fencing 失配
			lost := false
			m.mu.Lock()
			if _, ok := m.held[slot]; ok {
				delete(m.held, slot)
				lost = true
			}
			m.mu.Unlock()
			if lost {
				m.log.Warn("slot lease lost", "slot", slot)
				_, _ = m.r.SRem(ctx, setKey, slot).Result()
				if m.OnLose != nil {
					m.OnLose(ctx, slot)
				}
			}
		}
	}
	// gwidslots 集合带 TTL：实例崩溃后索引残留自动过期，不会永久指向无主槽位。
	if _, err := m.r.Expire(ctx, contract.RedisGwSlotsPfx+m.gatewayID, 3*m.ttl).Result(); err != nil {
		m.log.Warn("expire gws idslots failed", "err", err)
	}
}

// ensureSlotRegistered 幂等确认 gwidslots:{gatewayId} 包含本槽位（失败仅记录，
// 后续续租周期会持续重试直到成功）。
func (m *LeaseManager) ensureSlotRegistered(ctx context.Context, setKey string, slot uint32) {
	if _, err := m.r.SAdd(ctx, setKey, slot).Result(); err != nil {
		m.log.Error("register slot failed", "slot", slot, "err", err)
	}
}

// ValidateOwnership 消费侧 fencing 校验：读取 Redis 当前槽位租约，确认仍由本实例
// 持有且 fencing_token 未被继任者替换。
func (m *LeaseManager) ValidateOwnership(ctx context.Context, slot uint32) bool {
	cur, err := m.r.Get(ctx, contract.RedisSlotLeasePfx+itoa64(int64(slot))).Result()
	if err != nil {
		return false
	}
	var rec LeaseRecord
	if err := json.Unmarshal([]byte(cur), &rec); err != nil {
		return false
	}
	m.mu.Lock()
	held, ok := m.held[slot]
	m.mu.Unlock()
	if !ok {
		return false
	}
	return rec.GatewayID == m.gatewayID && rec.FencingToken == held.FencingToken
}

// FencingToken 返回本实例当前持有槽位的 fencing token（offset 提交带 fencing 校验用）。
func (m *LeaseManager) FencingToken(slot uint32) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.held[slot]
	if !ok {
		return 0, false
	}
	return rec.FencingToken, true
}

// Held 当前持有槽位（副本，已排序）。
func (m *LeaseManager) Held() []uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]uint32, 0, len(m.held))
	for s := range m.held {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// releaseAll 进程退出时主动释放（drain 语义：槽位尽快被冗余实例接管）。
func (m *LeaseManager) releaseAll(ctx context.Context) {
	m.mu.Lock()
	toRelease := make(map[uint32]LeaseRecord, len(m.held))
	for slot, rec := range m.held {
		toRelease[slot] = rec
	}
	m.held = make(map[uint32]LeaseRecord)
	m.mu.Unlock()
	for slot, rec := range toRelease {
		key := contract.RedisSlotLeasePfx + itoa64(int64(slot))
		_ = releaseLeaseScript.Run(ctx, m.r, []string{key}, m.gatewayID, itoa64(rec.FencingToken)).Err()
		_, _ = m.r.SRem(ctx, contract.RedisGwSlotsPfx+m.gatewayID, slot).Result()
		if m.OnLose != nil {
			m.OnLose(ctx, slot)
		}
	}
}

func itoa64(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
