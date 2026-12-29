// Package application 编排 ws-gateway 核心用例：连接注册 Hub、订阅索引、槽位租约、分区消费、权益复核与 ACK 转发。
package application

import (
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

// SubAck 订阅确认帧载荷（冻结契约见 docs/architecture/03-data-and-contracts.md）。
type SubAck struct {
	Action string `json:"action"`
	Count  int    `json:"count"`
}

// OutFrame 读循环按序排入写循环的控制帧（sub_ack / pong），经单一通道保证 FIFO 顺序。
type OutFrame struct {
	Type string
	Data any
}

// Conn 单条客户端 WebSocket 连接的服务端状态。
type Conn struct {
	UserID    string
	Subs      *domain.Subs
	Quotes    *domain.QuoteBuffer
	AlertCh   chan wsproto.AlertPush
	KlineCh   chan []byte          // 周期闭合 K 线（预编码 JSON 帧）
	KlineSubs *domain.KlinePeriods // K 线周期订阅（如 kline@1m）
	SysCh     chan wsproto.SysData
	ErrCh     chan wsproto.ErrorData // 非法帧/越权订阅错误提示通道（见 docs/architecture/05-security-and-api.md）
	ControlCh chan OutFrame          // 有序控制帧（sub_ack / pong）
	Done      chan struct{}
	CloseOnce sync.Once
	Ent       atomic.Pointer[domain.Entitlement] // 行情权益快照（atomic 整值替换）
}

// CloseOnceClose 幂等关闭连接退出信号通道。
func (c *Conn) CloseOnceClose() { c.CloseOnce.Do(func() { close(c.Done) }) }

const hubShards = 64

type connShard struct {
	mu    sync.RWMutex
	conns map[string]map[*Conn]struct{}
}

type symShard struct {
	mu       sync.RWMutex
	symIndex map[string]map[*Conn]struct{}
}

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

// Hub 本实例连接注册表、订阅反向索引与消息扇出中心。
// 全局锁按 64 分片拆分（用户连接按 userID、反向索引按 symKey），Count 走 O(1) 原子计数
// （容量口径见 docs/ops/deploy/ws-gateway-capacity.md）。
type Hub struct {
	connShards [hubShards]connShard
	symShards  [hubShards]symShard
	count      atomic.Int64
	total      *TotalGauge
	onSlowDrop func(tier, msgType string)
}

// NewHub 创建 64 分片的连接 Hub；total 可为 nil。
func NewHub(total *TotalGauge) *Hub {
	h := &Hub{total: total}
	for i := 0; i < hubShards; i++ {
		h.connShards[i].conns = make(map[string]map[*Conn]struct{})
		h.symShards[i].symIndex = make(map[string]map[*Conn]struct{})
	}
	return h
}

// WithSlowConsumerMetrics 注入慢消费者队列满丢弃指标回调（tier=free/vip, msgType=alert/kline）。
func (h *Hub) WithSlowConsumerMetrics(fn func(tier, msgType string)) *Hub {
	h.onSlowDrop = fn
	return h
}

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

func connShardOf(userID string) int { return int(fnv32a(userID) & (hubShards - 1)) }
func symShardOf(symKey string) int  { return int(fnv32a(symKey) & (hubShards - 1)) }

// Register 将新连接登记到对应用户分片并递增在线计数。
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

// DetachConn 仅从用户连接分片摘除连接并递减在线计数（不处理 symbol 反向索引，供分片锁清理路径调用）。
func (h *Hub) DetachConn(c *Conn) {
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
}

// Unregister 摘除连接并清理其全部反向索引，返回本实例引用计数归零的 symbol 列表。
func (h *Hub) Unregister(c *Conn) []string {
	h.DetachConn(c)
	return h.UnlinkSym(c, c.Subs.List()...)
}

// LinkSym 登记 symbol 反向索引，返回本实例首次从 0→1 的 symbol 列表。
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

// UnlinkSym 幂等摘除 symbol 反向索引，返回本实例引用计数归零的 symbol 列表。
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

// HasSym 返回当前实例是否仍有连接订阅了指定 symbol。
func (h *Hub) HasSym(symKey string) bool {
	sh := &h.symShards[symShardOf(symKey)]
	sh.mu.RLock()
	n := len(sh.symIndex[symKey])
	sh.mu.RUnlock()
	return n > 0
}

// Count 返回当前实例在线连接数（O(1) 原子读）。
func (h *Hub) Count() int { return int(h.count.Load()) }

// UserConns 返回指定用户当前在线连接列表快照。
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

// DispatchQuote 将行情推送到订阅该 symbol 的连接（丢旧保新缓冲），返回命中连接数。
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

// DispatchKlineFrame 将预编码的 K 线帧扇出至订阅对应 symbol 与周期的连接，返回投递连接数。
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
		default:
			h.recordSlowDrop(c, "kline")
		}
	}
	return n
}

// DeliverAlert 经高优先级独立通道向用户全部连接投递告警；用户不在线或全部通道满返回 false。
func (h *Hub) DeliverAlert(userID string, a wsproto.AlertPush) bool {
	delivered := false
	for _, c := range h.UserConns(userID) {
		select {
		case c.AlertCh <- a:
			delivered = true
		default:
			h.recordSlowDrop(c, "alert")
		}
	}
	return delivered
}

// UserIDs 返回当前在线用户 ID 列表快照。
func (h *Hub) UserIDs() []string {
	return h.UserIDsInShardRange(0, hubShards)
}

// UserIDsInShardRange 返回指定分片区间 [start, end) 内的在线用户 ID 快照（供心跳分批续期使用）。
func (h *Hub) UserIDsInShardRange(start, end int) []string {
	if start < 0 {
		start = 0
	}
	if end > hubShards {
		end = hubShards
	}
	out := make([]string, 0)
	for i := start; i < end; i++ {
		sh := &h.connShards[i]
		sh.mu.RLock()
		for uid := range sh.conns {
			out = append(out, uid)
		}
		sh.mu.RUnlock()
	}
	return out
}

// Symbols 返回本实例当前活跃订阅的 symbol 全集快照。
func (h *Hub) Symbols() []string {
	return h.SymbolsInShardRange(0, hubShards)
}

// SymbolsInShardRange 返回指定分片区间 [start, end) 内的活跃订阅 symbol 快照（供心跳分批续期使用）。
func (h *Hub) SymbolsInShardRange(start, end int) []string {
	if start < 0 {
		start = 0
	}
	if end > hubShards {
		end = hubShards
	}
	out := make([]string, 0)
	for i := start; i < end; i++ {
		sh := &h.symShards[i]
		sh.mu.RLock()
		for k := range sh.symIndex {
			out = append(out, k)
		}
		sh.mu.RUnlock()
	}
	return out
}

// DrainAll 优雅下线时遍历全部在线连接并执行通知回调。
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
