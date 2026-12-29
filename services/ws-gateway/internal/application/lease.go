package application

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/hqpush/gate/packages/contract"
)

// LeaseRecord 槽位租约记录（带单调版本与 fencing token，见 docs/architecture/03-data-and-contracts.md）。
type LeaseRecord struct {
	GatewayID    string `json:"gateway_id"`
	Version      int64  `json:"version"`
	FencingToken int64  `json:"fencing_token"`
}

// leaseScript 原子租约获取与续期：
// KEYS[1]=gwslease:{slot}，ARGV: gateway_id, ttl_ms, new_record_json, expected_fencing_token。
// 返回：1=新获取，2=匹配续期，0=他实例持有或 fencing 失配。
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

// releaseLeaseScript 原子释放租约：仅当 gateway_id 与 fencing_token 均匹配时才 DEL。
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

// LeaseManager 管理本实例 ws_push 槽位租约生命周期（acquire/renew/lose），
// 通过回调驱动分区消费者启停，多副本按 maxHeld 自然分摊槽位。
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

// NewLeaseManager 创建槽位租约管理器；maxHeld<=0 时默认最多持有 4 个槽位。
func NewLeaseManager(r *redis.Client, gatewayID string, slots []uint32, ttl time.Duration, maxHeld int, log *slog.Logger) *LeaseManager {
	if maxHeld <= 0 {
		maxHeld = 4
	}
	base := time.Now().UnixMilli()
	return &LeaseManager{
		r: r, gatewayID: gatewayID, slots: slots, maxHeld: maxHeld, ttl: ttl, log: log,
		held: make(map[uint32]LeaseRecord), ver: base, fencing: base,
	}
}

// Run 周期续租并阻塞直到 ctx 取消，取消后主动释放全部已持有租约。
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
			continue
		}

		candidate := rec
		if !isHeld {
			m.mu.Lock()
			m.ver++
			m.fencing++
			candidate = LeaseRecord{GatewayID: m.gatewayID, Version: m.ver, FencingToken: m.fencing}
			m.mu.Unlock()
		}
		key := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(slot), 10)
		val, _ := json.Marshal(candidate)
		res, err := leaseScript.Run(ctx, m.r, []string{key},
			m.gatewayID, m.ttl.Milliseconds(), string(val), strconv.FormatInt(candidate.FencingToken, 10)).Int()
		if err != nil {
			m.log.Error("lease script failed", "slot", slot, "err", err)
			continue
		}
		setKey := contract.RedisGwSlotsPfx + m.gatewayID
		switch res {
		case 1:
			m.mu.Lock()
			m.held[slot] = candidate
			m.mu.Unlock()
			m.log.Info("slot lease acquired", "slot", slot, "version", candidate.Version, "fencing", candidate.FencingToken)
			m.ensureSlotRegistered(ctx, setKey, slot)
			if m.OnAcquire != nil {
				m.OnAcquire(ctx, slot)
			}
		case 2:
			wasHeld := false
			m.mu.Lock()
			if cur, ok := m.held[slot]; !ok || cur.FencingToken != candidate.FencingToken {
				m.held[slot] = candidate
				wasHeld = true
			}
			m.mu.Unlock()
			m.ensureSlotRegistered(ctx, setKey, slot)
			if wasHeld && m.OnAcquire != nil {
				m.OnAcquire(ctx, slot)
			}
		default:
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
	if _, err := m.r.Expire(ctx, contract.RedisGwSlotsPfx+m.gatewayID, 3*m.ttl).Result(); err != nil {
		m.log.Warn("expire gws idslots failed", "err", err)
	}
}

func (m *LeaseManager) ensureSlotRegistered(ctx context.Context, setKey string, slot uint32) {
	if _, err := m.r.SAdd(ctx, setKey, slot).Result(); err != nil {
		m.log.Error("register slot failed", "slot", slot, "err", err)
	}
}

// ValidateOwnership 校验 Redis 中槽位租约是否仍归属本实例且 fencing_token 未被替换。
func (m *LeaseManager) ValidateOwnership(ctx context.Context, slot uint32) bool {
	cur, err := m.r.Get(ctx, contract.RedisSlotLeasePfx+strconv.FormatUint(uint64(slot), 10)).Result()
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

// FencingToken 返回本实例当前持有槽位的 fencing_token。
func (m *LeaseManager) FencingToken(slot uint32) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.held[slot]
	if !ok {
		return 0, false
	}
	return rec.FencingToken, true
}

// Held 返回当前持有槽位的升序副本。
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

func (m *LeaseManager) releaseAll(ctx context.Context) {
	m.mu.Lock()
	toRelease := make(map[uint32]LeaseRecord, len(m.held))
	for slot, rec := range m.held {
		toRelease[slot] = rec
	}
	m.held = make(map[uint32]LeaseRecord)
	m.mu.Unlock()
	for slot, rec := range toRelease {
		key := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(slot), 10)
		_ = releaseLeaseScript.Run(ctx, m.r, []string{key}, m.gatewayID, strconv.FormatInt(rec.FencingToken, 10)).Err()
		_, _ = m.r.SRem(ctx, contract.RedisGwSlotsPfx+m.gatewayID, slot).Result()
		if m.OnLose != nil {
			m.OnLose(ctx, slot)
		}
	}
}
