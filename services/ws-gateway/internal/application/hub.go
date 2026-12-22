// Package application 用例编排：连接 Hub、订阅索引、槽位租约与 ws_push 分区消费。
package application

import (
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

// SubAck 订阅确认帧载荷（冻结契约：{"action":"subscribe","count":N}）。
type SubAck struct {
	Action string `json:"action"`
	Count  int    `json:"count"`
}

// OutFrame 读循环按序排入写循环的控制帧（子订阅确认/pong 等），
// 经单一通道保证同连接控制帧 FIFO 顺序。
type OutFrame struct {
	Type string
	Data any
}

// Conn 一条客户端连接的服务端状态。
type Conn struct {
	UserID    string
	Subs      *domain.Subs
	Quotes    *domain.QuoteBuffer
	AlertCh   chan wsproto.AlertPush
	KlineCh   chan []byte          // 周期闭合 K 线（预编码 JSON 帧，B21 低频：每 symbol 每周期 1 条）
	KlineSubs *domain.KlinePeriods // K 线周期订阅（channels kline@1m 等）
	SysCh     chan wsproto.SysData
	ErrCh     chan wsproto.ErrorData // 非法帧/越权订阅错误提示通道（docs/11 §2.3）
	PongCh    chan struct{}          // 应用层 ping → pong 帧触发（cap=1 非阻塞；兼容旧路径）
	ControlCh chan OutFrame          // 有序列化控制帧（sub_ack / pong client_ts 回显）
	Done      chan struct{}
	CloseOnce sync.Once
	Ent       atomic.Pointer[domain.Entitlement] // B22 行情权益快照（atomic 整值替换：建连 Store，复核器周期更新；读用 Load）
}

// CloseOnceClose 幂等关闭连接。
func (c *Conn) CloseOnceClose() { c.CloseOnce.Do(func() { close(c.Done) }) }

const hubShards = 64

// connShard 按 fnv32a(userID)%64 分片的用户连接集合。
type connShard struct {
	mu    sync.RWMutex
	conns map[string]map[*Conn]struct{}
}

// symShard 按 fnv32a(symKey)%64 分片的订阅反向索引。
type symShard struct {
	mu       sync.RWMutex
	symIndex map[string]map[*Conn]struct{}
}

// fnv32a FNV-1a 32-bit（内联实现避免每次分配 hash.Hash32）。
func fnv32a(s string) uint32 {
	const (
		offset32 = 2166136261
		prime32  = 16777619
	)
	h := uint32(offset32)
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= prime32
	}
	return h
}

// Hub 本实例连接注册表、订阅反向索引与消息分发。
// symIndex 为进程内扇出索引（symKey -> 订阅连接）：Dispatch 由"全连接扫描"降为
// "仅命中连接"——20 万连接目标下逐 tick 扫描全部连接是不可接受的 CPU 开销。
// 全局单锁拆为 64 分片（用户连接按 userID、反向索引按 symKey），Count 走原子计数。
type Hub struct {
	connShards [hubShards]connShard
	symShards  [hubShards]symShard
	count      atomic.Int64
	total      *TotalGauge
	onSlowDrop func(tier, msgType string) // 慢消费者队列满丢弃回调（指标）
}

// WithSlowConsumerMetrics 注入慢消费者队列满丢弃指标回调（tier=free/vip, msgType=alert/kline）。
func (h *Hub) WithSlowConsumerMetrics(fn func(tier, msgType string)) *Hub {
	h.onSlowDrop = fn
	return h
}

// connTier 归一化连接套餐档位标签：vip1~vip3 -> vip，其余 -> free。
func connTier(c *Conn) string {
	if c != nil {
		if ent := c.Ent.Load(); ent != nil && ent.IsVip() {
			return "vip"
		}
	}
	return domain.PlanFree
}

func (h *Hub) recordSlowDrop(c *Conn, msgType string) {
	if h.onSlowDrop != nil {
		h.onSlowDrop(connTier(c), msgType)
	}
}

func NewHub(total *TotalGauge) *Hub {
	h := &Hub{total: total}
	for i := 0; i < hubShards; i++ {
		h.connShards[i].conns = make(map[string]map[*Conn]struct{})
		h.symShards[i].symIndex = make(map[string]map[*Conn]struct{})
	}
	return h
}

func connShardOf(userID string) int { return int(fnv32a(userID) & (hubShards - 1)) }
func symShardOf(symKey string) int  { return int(fnv32a(symKey) & (hubShards - 1)) }

func (h *Hub) Register(c *Conn) {
	sh := &h.connShards[connShardOf(c.UserID)]
	sh.mu.Lock()
	set, ok := sh.conns[c.UserID]
	if !ok {
		set = make(map[*Conn]struct{})
		sh.conns[c.UserID] = set
	}
	set[c] = struct{}{}
	sh.mu.Unlock()
	h.count.Add(1)
	if h.total != nil {
		h.total.Add(1)
	}
}

// Unregister 摘除连接并返回本实例引用计数归零（不再有任何连接订阅）的 symbol。
func (h *Hub) Unregister(c *Conn) []string {
	sh := &h.connShards[connShardOf(c.UserID)]
	sh.mu.Lock()
	if set, ok := sh.conns[c.UserID]; ok {
		delete(set, c)
		if len(set) == 0 {
			delete(sh.conns, c.UserID)
		}
	}
	sh.mu.Unlock()
	h.count.Add(-1)
	if h.total != nil {
		h.total.Add(-1)
	}
	// 反向索引摘除：调用方保证此时该连接的读循环已退出，Subs 不再变更
	return h.UnlinkSym(c, c.Subs.List()...)
}

// LinkSym 反向索引登记：serveConn 在 Subs 实际接纳后调用，键与 Subs 精确一致。
// 返回本实例上首次从 0→1（此前无任何连接订阅）的 symbol 列表。
func (h *Hub) LinkSym(c *Conn, symKeys ...string) []string {
	var added []string
	for _, k := range symKeys {
		sh := &h.symShards[symShardOf(k)]
		sh.mu.Lock()
		set, ok := sh.symIndex[k]
		if !ok {
			set = make(map[*Conn]struct{})
			sh.symIndex[k] = set
		}
		if len(set) == 0 {
			added = append(added, k)
		}
		set[c] = struct{}{}
		sh.mu.Unlock()
	}
	return added
}

// UnlinkSym 反向索引摘除（幂等，未登记键安全）。
// 返回本实例引用计数归零的 symbol 列表。
func (h *Hub) UnlinkSym(c *Conn, symKeys ...string) []string {
	var removed []string
	for _, k := range symKeys {
		sh := &h.symShards[symShardOf(k)]
		sh.mu.Lock()
		if conns, ok := sh.symIndex[k]; ok {
			if _, subscribed := conns[c]; subscribed {
				delete(conns, c)
				if len(conns) == 0 {
					delete(sh.symIndex, k)
					removed = append(removed, k)
				}
			}
		}
		sh.mu.Unlock()
	}
	return removed
}

// Count 当前实例连接数（O(1) 原子读）。
func (h *Hub) Count() int { return int(h.count.Load()) }

// UserConns 返回某用户的全部连接（快照）。
func (h *Hub) UserConns(userID string) []*Conn {
	sh := &h.connShards[connShardOf(userID)]
	sh.mu.RLock()
	set := sh.conns[userID]
	out := make([]*Conn, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sh.mu.RUnlock()
	return out
}

// DispatchQuote 行情分发：仅投给反向索引中订阅了该 symbol 的连接（丢旧保新缓冲）。
// 返回实际投递的连接数。
func (h *Hub) DispatchQuote(symKey string, q wsproto.QuotePush) int {
	sh := &h.symShards[symShardOf(symKey)]
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	n := 0
	for c := range sh.symIndex[symKey] {
		c.Quotes.Push(q)
		n++
	}
	return n
}

// DispatchKline 周期闭合 K 线分发（兼容入口）：预编码一次 JSON 帧再扇出。
func (h *Hub) DispatchKline(symKey string, periodMin int32, k wsproto.KlinePush) int {
	frame, err := wsproto.Encode(wsproto.TypeKline, k)
	if err != nil {
		return 0
	}
	return h.DispatchKlineFrame(symKey, periodMin, frame)
}

// DispatchKlineFrame 分发已预编码的 K 线帧：反向索引命中 symbol 的连接里再按周期过滤。
// 返回实际投递的连接数。
func (h *Hub) DispatchKlineFrame(symKey string, periodMin int32, frame []byte) int {
	sh := &h.symShards[symShardOf(symKey)]
	sh.mu.RLock()
	defer sh.mu.RUnlock()
	n := 0
	period := strconv.FormatInt(int64(periodMin), 10)
	for c := range sh.symIndex[symKey] {
		if !c.KlineSubs.Has(period) {
			continue
		}
		select {
		case c.KlineCh <- frame:
			n++
		default: // K 线缓冲满：丢旧保新语义下允许跳过（下周期即有新 bar）
			h.recordSlowDrop(c, "kline")
		}
	}
	return n
}

// DeliverAlert 告警分发：高优先级通道（独立于行情缓冲，docs/07 §5.1）。
// 用户不在线/不在本实例返回 false（记录保持 PENDING，等待补拉）。
func (h *Hub) DeliverAlert(userID string, a wsproto.AlertPush) bool {
	delivered := false
	for _, c := range h.UserConns(userID) {
		select {
		case c.AlertCh <- a:
			delivered = true
		default:
			// 单连接队列满：跳过该连接继续尝试同用户其他连接（多端/多标签页）；
			// 全部失败返回 false，保留 PENDING 等待补拉。
			h.recordSlowDrop(c, "alert")
		}
	}
	return delivered
}

// UserIDs 当前在线用户列表（快照）。
func (h *Hub) UserIDs() []string {
	out := make([]string, 0)
	for i := 0; i < hubShards; i++ {
		sh := &h.connShards[i]
		sh.mu.RLock()
		for uid := range sh.conns {
			out = append(out, uid)
		}
		sh.mu.RUnlock()
	}
	return out
}

// Symbols 本实例订阅的 symbol 全集（反向索引键；心跳续期 symgw/gwsubs 索引用）。
func (h *Hub) Symbols() []string {
	out := make([]string, 0)
	for i := 0; i < hubShards; i++ {
		sh := &h.symShards[i]
		sh.mu.RLock()
		for k := range sh.symIndex {
			out = append(out, k)
		}
		sh.mu.RUnlock()
	}
	return out
}

// DrainAll 优雅下线：通知全部连接重连。
func (h *Hub) DrainAll(notify func(c *Conn)) {
	var all []*Conn
	for i := 0; i < hubShards; i++ {
		sh := &h.connShards[i]
		sh.mu.RLock()
		for _, set := range sh.conns {
			for c := range set {
				all = append(all, c)
			}
		}
		sh.mu.RUnlock()
	}
	for _, c := range all {
		notify(c)
	}
}
