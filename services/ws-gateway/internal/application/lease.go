package application

import (
	"context"
	"encoding/json"
	"log/slog"
	"sort"
	"strconv"
	"strings"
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

type heldLease struct {
	rec        LeaseRecord
	registered bool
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
	r          *redis.Client
	gatewayID  string
	slots      []uint32
	scanOffset int
	maxHeld    int
	ttl        time.Duration

	OnAcquire func(ctx context.Context, slot uint32)
	OnLose    func(ctx context.Context, slot uint32)

	log     *slog.Logger
	mu      sync.Mutex
	held    map[uint32]heldLease
	ver     int64
	fencing int64
}

// NewLeaseManager 创建槽位租约管理器；maxHeld<=0 时默认最多持有 4 个槽位。
func NewLeaseManager(r *redis.Client, gatewayID string, slots []uint32, ttl time.Duration, maxHeld int, log *slog.Logger) *LeaseManager {
	if maxHeld <= 0 {
		maxHeld = 4
	}
	scanOffset := 0
	if len(slots) > 0 {
		scanOffset = int(fnv32a(gatewayID) % uint32(len(slots)))
	}
	base := time.Now().UnixMilli()
	return &LeaseManager{
		r: r, gatewayID: gatewayID, slots: slots, scanOffset: scanOffset, maxHeld: maxHeld, ttl: ttl, log: log,
		held: make(map[uint32]heldLease), ver: base, fencing: base,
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

type renewEntry struct {
	slot uint32
	item heldLease
	val  string
}

func (m *LeaseManager) tick(ctx context.Context) {
	setKey := contract.RedisGwSlotsPfx + m.gatewayID

	// 1) Pipeline 批量续期当前已持有槽位租约。
	m.mu.Lock()
	renewList := make([]renewEntry, 0, len(m.held))
	for slot, item := range m.held {
		raw, _ := json.Marshal(item.rec)
		renewList = append(renewList, renewEntry{slot: slot, item: item, val: string(raw)})
	}
	m.mu.Unlock()

	var unregistered []uint32
	if len(renewList) > 0 {
		unregistered = m.renewHeldBatch(ctx, setKey, renewList)
	}

	// 2) 若当前持有槽位数未达上限，按 gatewayID 哈希偏移起始下标扫描候选槽位，避免多副本冷启动抢占惊群。
	for i := 0; i < len(m.slots); i++ {
		slot := m.slots[(m.scanOffset+i)%len(m.slots)]
		m.mu.Lock()
		_, isHeld := m.held[slot]
		heldCount := len(m.held)
		if isHeld || heldCount >= m.maxHeld {
			m.mu.Unlock()
			if heldCount >= m.maxHeld {
				break
			}
			continue
		}
		m.ver++
		m.fencing++
		candidate := LeaseRecord{GatewayID: m.gatewayID, Version: m.ver, FencingToken: m.fencing}
		m.mu.Unlock()

		key := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(slot), 10)
		val, _ := json.Marshal(candidate)
		res, err := leaseScript.Run(ctx, m.r, []string{key},
			m.gatewayID, m.ttl.Milliseconds(), string(val), strconv.FormatInt(candidate.FencingToken, 10)).Int()
		if err != nil {
			m.log.Error("lease script failed", "slot", slot, "err", err)
			continue
		}
		if res == 1 || res == 2 {
			m.mu.Lock()
			m.held[slot] = heldLease{rec: candidate, registered: false}
			m.mu.Unlock()
			m.log.Info("slot lease acquired", "slot", slot, "version", candidate.Version, "fencing", candidate.FencingToken)
			unregistered = append(unregistered, slot)
			if m.OnAcquire != nil {
				m.OnAcquire(ctx, slot)
			}
		}
	}

	// 3) 合并补齐本轮未登记槽位（仅执行一次 SAdd）；再续期 gwidslots:{gatewayID}，
	//    若 EXPIRE 返回 false（Redis 键被驱逐），自动重建已登记槽位集合实现自愈。
	if len(unregistered) > 0 {
		m.ensureSlotsRegistered(ctx, setKey, unregistered)
	}
	registeredSlots := m.snapshotRegisteredSlots()
	if len(registeredSlots) > 0 {
		existed, err := m.r.Expire(ctx, setKey, 3*m.ttl).Result()
		if err != nil {
			m.log.Warn("expire gws idslots failed", "err", err)
		} else if !existed {
			m.ensureSlotsRegistered(ctx, setKey, registeredSlots)
			if _, e := m.r.Expire(ctx, setKey, 3*m.ttl).Result(); e != nil {
				m.log.Warn("expire rebuilt gws idslots failed", "err", e)
			}
		}
	}
}

func (m *LeaseManager) renewHeldBatch(ctx context.Context, setKey string, list []renewEntry) []uint32 {
	results, errs := m.execRenewPipeline(ctx, list, false)
	needEval := false
	for _, err := range errs {
		if err != nil && strings.HasPrefix(err.Error(), "NOSCRIPT") {
			needEval = true
			break
		}
	}
	if needEval {
		results, errs = m.execRenewPipeline(ctx, list, true)
	}
	var unregistered []uint32
	for i, entry := range list {
		if errs[i] != nil {
			m.log.Error("lease script failed", "slot", entry.slot, "err", errs[i])
			continue
		}
		if results[i] == 1 || results[i] == 2 {
			if !entry.item.registered {
				unregistered = append(unregistered, entry.slot)
			}
			continue
		}
		lost := false
		m.mu.Lock()
		if cur, ok := m.held[entry.slot]; ok && cur.rec.FencingToken == entry.item.rec.FencingToken {
			delete(m.held, entry.slot)
			lost = true
		}
		m.mu.Unlock()
		if lost {
			m.log.Warn("slot lease lost", "slot", entry.slot)
			_, _ = m.r.SRem(ctx, setKey, entry.slot).Result()
			if m.OnLose != nil {
				m.OnLose(ctx, entry.slot)
			}
		}
	}
	return unregistered
}

func (m *LeaseManager) execRenewPipeline(ctx context.Context, list []renewEntry, useEval bool) ([]int, []error) {
	pipe := m.r.Pipeline()
	cmds := make([]*redis.Cmd, len(list))
	ttlMs := m.ttl.Milliseconds()
	for i, entry := range list {
		key := contract.RedisSlotLeasePfx + strconv.FormatUint(uint64(entry.slot), 10)
		args := []any{m.gatewayID, ttlMs, entry.val, strconv.FormatInt(entry.item.rec.FencingToken, 10)}
		if useEval {
			cmds[i] = leaseScript.Eval(ctx, pipe, []string{key}, args...)
		} else {
			cmds[i] = leaseScript.EvalSha(ctx, pipe, []string{key}, args...)
		}
	}
	_, _ = pipe.Exec(ctx)
	results := make([]int, len(list))
	errs := make([]error, len(list))
	for i, cmd := range cmds {
		v, err := cmd.Int()
		results[i] = v
		errs[i] = err
	}
	return results, errs
}

func (m *LeaseManager) snapshotRegisteredSlots() []uint32 {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]uint32, 0, len(m.held))
	for slot, item := range m.held {
		if item.registered {
			out = append(out, slot)
		}
	}
	return out
}

func (m *LeaseManager) ensureSlotsRegistered(ctx context.Context, setKey string, slots []uint32) {
	if len(slots) == 0 {
		return
	}
	members := make([]any, len(slots))
	for i, s := range slots {
		members[i] = s
	}
	if _, err := m.r.SAdd(ctx, setKey, members...).Result(); err != nil {
		m.log.Error("register slot failed", "slots", slots, "err", err)
		return
	}
	m.mu.Lock()
	for _, s := range slots {
		if item, ok := m.held[s]; ok {
			item.registered = true
			m.held[s] = item
		}
	}
	m.mu.Unlock()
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
	return rec.GatewayID == m.gatewayID && rec.FencingToken == held.rec.FencingToken
}

// FencingToken 返回本实例当前持有槽位的 fencing_token。
func (m *LeaseManager) FencingToken(slot uint32) (int64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	item, ok := m.held[slot]
	if !ok {
		return 0, false
	}
	return item.rec.FencingToken, true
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
	for slot, item := range m.held {
		toRelease[slot] = item.rec
	}
	m.held = make(map[uint32]heldLease)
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
