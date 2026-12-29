// Package transport 提供 ws-gateway WebSocket 接入层：Upgrade 鉴权与限流、分片同步、命令帧路由与读写循环。
package transport

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

// SubscriptionOps 订阅索引同步端口（由 application.SubIndex 实现）。
type SubscriptionOps interface {
	Subscribe(ctx context.Context, symKeys ...string) error
	Unsubscribe(ctx context.Context, symKeys ...string) error
}

// Acker 客户端 ACK 异步转发端口（由 application.AckForwarder 实现）。
type Acker interface {
	AckAsync(deliveryID, userID string)
}

// UserVipStore 建连时用户套餐权益读取端口（由 infrastructure.RedisUserVipStore 实现）。
type UserVipStore interface {
	PlanType(ctx context.Context, uid string) (string, bool)
}

type userConnShard struct {
	mu    sync.Mutex
	conns map[string]int
}

type activeConnShard struct {
	mu    sync.Mutex
	conns map[*websocket.Conn]struct{}
}

// WSServer WebSocket 接入服务，负责握手鉴权、连接配额、优雅摘流与消息读写编排。
type WSServer struct {
	upgrader  websocket.Upgrader
	auth      Authenticator
	subs      SubscriptionOps
	hub       *application.Hub
	acker     Acker
	log       *slog.Logger
	maxSubs   int
	frameRate int
	userVip   UserVipStore
	router    *FrameRouter

	maxConns        int
	maxConnsPerUser int
	pingInterval    time.Duration
	readTimeout     time.Duration
	active          atomic.Int64
	draining        atomic.Bool

	userShards     [stripeCount]userConnShard
	onReject       func()
	onPing         func()
	onPushLatency  func(ms float64)
	allowedOrigins map[string]struct{}
	originCheck    func(*http.Request) bool

	subLocks          StripedLocker
	symStripeVer      [stripeCount]uint64
	presenceLocks     StripedLocker
	presenceStripeVer [stripeCount]uint64

	connWG     sync.WaitGroup
	connShards [stripeCount]activeConnShard
}

// NewWSServer 创建 WebSocket 接入服务实例。
func NewWSServer(auth Authenticator, subs SubscriptionOps, hub *application.Hub, acker Acker, log *slog.Logger, maxSubs, frameRate int, userVip UserVipStore) *WSServer {
	s := &WSServer{
		upgrader:        websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, WriteBufferPool: &sync.Pool{}},
		auth:            auth,
		subs:            subs,
		hub:             hub,
		acker:           acker,
		log:             log,
		maxSubs:         maxSubs,
		frameRate:       frameRate,
		userVip:         userVip,
		maxConnsPerUser: 10,
		readTimeout:     90 * time.Second,
		originCheck:     defaultOriginCheck,
	}
	for i := 0; i < stripeCount; i++ {
		s.userShards[i].conns = make(map[string]int)
		s.connShards[i].conns = make(map[*websocket.Conn]struct{})
	}
	s.router = s.newFrameRouter()
	return s
}

// WithConnectionLimit 设置单实例最大在线连接数与拒绝回调（见 docs/ops/deploy/ws-gateway-capacity.md）。
func (s *WSServer) WithConnectionLimit(maxConns int, onReject func()) *WSServer {
	s.maxConns = maxConns
	s.onReject = onReject
	return s
}

// WithMaxConnsPerUser 设置单用户最大在线连接数（<=0 不限；超限返回 HTTP 429）。
func (s *WSServer) WithMaxConnsPerUser(n int) *WSServer {
	s.maxConnsPerUser = n
	return s
}

// WithAllowedOrigins 设置 Origin 白名单（空列表恢复默认同源校验）。
func (s *WSServer) WithAllowedOrigins(origins []string) *WSServer {
	clean := make(map[string]struct{}, len(origins))
	for _, o := range origins {
		o = strings.TrimSpace(o)
		if o != "" {
			clean[o] = struct{}{}
		}
	}
	s.allowedOrigins = clean
	if len(clean) > 0 {
		check := func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			if _, ok := clean["*"]; ok {
				return true
			}
			_, ok := clean[origin]
			return ok
		}
		s.originCheck = check
		s.upgrader.CheckOrigin = check
	} else {
		s.originCheck = defaultOriginCheck
		s.upgrader.CheckOrigin = nil
	}
	return s
}

func (s *WSServer) checkOrigin(r *http.Request) bool {
	if s.originCheck != nil {
		return s.originCheck(r)
	}
	return defaultOriginCheck(r)
}

// WithPushLatencyMetrics 注入行情/告警下行端到端延迟观测回调（毫秒）。
func (s *WSServer) WithPushLatencyMetrics(fn func(ms float64)) *WSServer {
	s.onPushLatency = fn
	return s
}

// WithKeepalive 设置服务端主动 ping 周期、读超时与 ping 计数回调。
func (s *WSServer) WithKeepalive(pingInterval, readTimeout time.Duration, onPing func()) *WSServer {
	s.pingInterval = pingInterval
	if readTimeout > 0 {
		s.readTimeout = readTimeout
	}
	s.onPing = onPing
	return s
}

// SetDraining 进入摘流状态，拒绝所有新的 WebSocket 握手请求。
func (s *WSServer) SetDraining() { s.draining.Store(true) }

// Draining 返回当前是否处于摘流状态。
func (s *WSServer) Draining() bool { return s.draining.Load() }

// ActiveConns 返回当前占用连接名额数（含握手与在线连接）。
func (s *WSServer) ActiveConns() int64 { return s.active.Load() }

func (s *WSServer) snapshotActiveConns() []*websocket.Conn {
	var conns []*websocket.Conn
	for i := 0; i < stripeCount; i++ {
		sh := &s.connShards[i]
		sh.mu.Lock()
		for c := range sh.conns {
			conns = append(conns, c)
		}
		sh.mu.Unlock()
	}
	return conns
}

// Drain 向全部活跃连接发送 CloseGoingAway 帧并等待清理完成；超时后强制关闭剩余连接，返回仍未清理数。
func (s *WSServer) Drain(ctx context.Context) int {
	s.SetDraining()
	conns := s.snapshotActiveConns()

	deadline := time.Now().Add(time.Second)
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) < time.Second {
		deadline = dl
	}
	for _, conn := range conns {
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server draining"), deadline)
	}

	done := make(chan struct{})
	go func() {
		s.connWG.Wait()
		close(done)
	}()
	select {
	case <-done:
		return 0
	case <-ctx.Done():
	}

	remaining := s.snapshotActiveConns()
	for _, conn := range remaining {
		_ = conn.Close()
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	select {
	case <-done:
		return 0
	case <-cleanupCtx.Done():
		return len(remaining)
	}
}

func (s *WSServer) reserve() bool {
	if s.maxConns <= 0 {
		s.active.Add(1)
		return true
	}
	for {
		cur := s.active.Load()
		if cur >= int64(s.maxConns) {
			return false
		}
		if s.active.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (s *WSServer) reserveUser(userID string) bool {
	if s.maxConnsPerUser <= 0 {
		return true
	}
	sh := &s.userShards[StripeIndex(userID)]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.conns == nil {
		sh.conns = make(map[string]int)
	}
	if sh.conns[userID] >= s.maxConnsPerUser {
		return false
	}
	sh.conns[userID]++
	return true
}

func (s *WSServer) releaseUser(userID string) {
	if s.maxConnsPerUser <= 0 {
		return
	}
	sh := &s.userShards[StripeIndex(userID)]
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if n := sh.conns[userID]; n <= 1 {
		delete(sh.conns, userID)
	} else {
		sh.conns[userID] = n - 1
	}
}

func (s *WSServer) reject(w http.ResponseWriter, reason string) {
	s.rejectStatus(w, http.StatusServiceUnavailable, reason)
}

func (s *WSServer) rejectStatus(w http.ResponseWriter, status int, reason string) {
	if s.onReject != nil {
		s.onReject()
	}
	w.Header().Set("Retry-After", "5")
	http.Error(w, reason, status)
}

// ServeHTTP 处理 /ws 升级请求：依次完成摘流/容量门禁、Origin 校验、鉴权与单用户名额预占后进入连接循环。
func (s *WSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		s.reject(w, "server draining")
		return
	}
	if !s.reserve() {
		s.reject(w, "server connection limit reached")
		return
	}
	defer s.active.Add(-1)

	token := r.URL.Query().Get("token")
	chosenProto := ""
	if token == "" && len(websocket.Subprotocols(r)) > 0 {
		chosenProto = websocket.Subprotocols(r)[0]
		token = chosenProto
	}
	if !s.checkOrigin(r) {
		http.Error(w, "request origin not allowed", http.StatusForbidden)
		return
	}

	userID, ok := s.authenticateAndReserve(w, r, token)
	if !ok {
		return
	}
	defer s.releaseUser(userID)

	var respHeader http.Header
	if chosenProto != "" {
		respHeader = http.Header{"Sec-WebSocket-Protocol": []string{chosenProto}}
	}
	conn, err := s.upgrader.Upgrade(w, r, respHeader)
	if err != nil {
		return
	}

	sh := &s.connShards[StripeIndex(userID)]
	sh.mu.Lock()
	if s.draining.Load() {
		sh.mu.Unlock()
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server draining"), time.Now().Add(time.Second))
		_ = conn.Close()
		return
	}
	s.connWG.Add(1)
	if sh.conns == nil {
		sh.conns = make(map[*websocket.Conn]struct{})
	}
	sh.conns[conn] = struct{}{}
	sh.mu.Unlock()
	defer func() {
		sh.mu.Lock()
		delete(sh.conns, conn)
		sh.mu.Unlock()
		s.connWG.Done()
	}()

	s.serveConn(r.Context(), conn, userID)
}
