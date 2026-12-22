// Package transport WebSocket 接入层：Upgrade 复核 JWT、订阅/ACK 协议、读写循环。
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
	"github.com/hqpush/gate/services/ws-gateway/internal/repository"
)

// Authenticator Upgrade 阶段业务授权（docs/07 §5.3：ws-gateway 二次校验短期 token）。
type Authenticator interface {
	VerifyToken(token string) (userID string, err error)
}

// TicketStore 开发者 WS 票据存取（Redis 实现：open:ws:{ticket} → uid，60s TTL，取后即焚）。
type TicketStore interface {
	Take(ctx context.Context, ticket string) (uid string, ok bool)
}

// TicketPeeker 可选两阶段票据读取能力：先非破坏性 Peek 获取 uid，
// 通过 Origin/名额预占后再 Take（GETDEL）原子消耗。
type TicketPeeker interface {
	Peek(ctx context.Context, ticket string) (uid string, ok bool)
}

// errTicketPeekUnsupported 兼容仅实现 Take 的旧 TicketStore（回落单阶段校验）。
var errTicketPeekUnsupported = errors.New("ticket store does not support peek")

// TicketAuth 开发者 WS 票据分支（docs/11 §5.2，B18-3）：token 形如 tk_<hex> 时走票据，
// 否则回落 inner（用户 JWT）。票据由 biz-service /open/v1/ws-ticket 签发。
type TicketAuth struct {
	inner Authenticator
	store TicketStore
}

func NewTicketAuth(inner Authenticator, store TicketStore) *TicketAuth {
	return &TicketAuth{inner: inner, store: store}
}

func (a *TicketAuth) VerifyToken(token string) (string, error) {
	if len(token) > 3 && token[:3] == "tk_" {
		if a.store == nil {
			return "", errors.New("ticket auth unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		uid, ok := a.store.Take(ctx, token)
		if !ok {
			return "", errors.New("invalid or expired ticket")
		}
		return uid, nil
	}
	return a.inner.VerifyToken(token)
}

// VerifyTokenRequest 带 HTTP 请求上下文的票据校验：
// 在消耗一次性 GETDEL 票据前先确认确为 WebSocket Upgrade 请求，并透传 r.Context()。
func (a *TicketAuth) VerifyTokenRequest(r *http.Request, token string) (string, error) {
	if isTicketToken(token) {
		if !websocket.IsWebSocketUpgrade(r) {
			return "", errors.New("ticket auth requires websocket upgrade")
		}
		return a.TakeTicket(r.Context(), token)
	}
	return a.inner.VerifyToken(token)
}

func isTicketToken(token string) bool {
	return len(token) > 3 && token[:3] == "tk_"
}

// PeekTicket 非破坏性解析票据对应的 uid（不消耗一次性票据）；非票据 token 回落 inner JWT。
func (a *TicketAuth) PeekTicket(ctx context.Context, token string) (string, error) {
	if !isTicketToken(token) {
		return a.inner.VerifyToken(token)
	}
	if a.store == nil {
		return "", errors.New("ticket auth unavailable")
	}
	peeker, ok := a.store.(TicketPeeker)
	if !ok {
		return "", errTicketPeekUnsupported
	}
	uid, ok := peeker.Peek(ctx, token)
	if !ok {
		return "", errors.New("invalid or expired ticket")
	}
	return uid, nil
}

// TakeTicket 原子消耗一次性票据（GETDEL）；非票据 token 回落 inner JWT。
func (a *TicketAuth) TakeTicket(ctx context.Context, token string) (string, error) {
	if !isTicketToken(token) {
		return a.inner.VerifyToken(token)
	}
	if a.store == nil {
		return "", errors.New("ticket auth unavailable")
	}
	uid, ok := a.store.Take(ctx, token)
	if !ok {
		return "", errors.New("invalid or expired ticket")
	}
	return uid, nil
}

// JWTAuth HS256 实现，claims: uid/exp/typ（docs/11 §7.1 契约：typ 必须 = access，
// refresh token 不得用于 WS；uid 数值 claim 由 biz-service TokenService 统一签发）。
type JWTAuth struct{ secret []byte }

func NewJWTAuth(secret string) *JWTAuth { return &JWTAuth{secret: []byte(secret)} }

func (a *JWTAuth) VerifyToken(token string) (string, error) {
	t, err := jwt.Parse(token, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return a.secret, nil
	}, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil || !t.Valid {
		return "", errors.New("invalid token")
	}
	claims, ok := t.Claims.(jwt.MapClaims)
	if !ok {
		return "", errors.New("invalid claims")
	}
	if typ, _ := claims["typ"].(string); typ != "access" {
		return "", errors.New("token type must be access")
	}
	uid, ok := claims["uid"].(string)
	if !ok || uid == "" {
		return "", errors.New("missing uid")
	}
	return uid, nil
}

// SubscriptionOps 订阅变更（application.SubIndex 适配）。
type SubscriptionOps interface {
	Subscribe(ctx context.Context, symKeys ...string) error
	Unsubscribe(ctx context.Context, symKeys ...string) error
}

// Acker ACK 转发队列。
type Acker interface {
	AckAsync(deliveryID, userID string)
}

// WSServer WebSocket 服务。
type WSServer struct {
	upgrader  websocket.Upgrader
	auth      Authenticator
	subs      SubscriptionOps
	hub       *application.Hub
	acker     Acker
	log       *slog.Logger
	maxSubs   int
	frameRate int
	userVip   repository.UserVipStore // B22 权益读取（建连初始化；复核器独立于本结构）

	maxConns        int           // 单实例最大在线连接数（<=0 不限）
	maxConnsPerUser int           // 单用户最大在线连接数（<=0 不限；默认 10）
	pingInterval    time.Duration // 服务端主动 ping 周期（<=0 关闭）
	readTimeout     time.Duration // 连接读超时
	active          atomic.Int64  // 当前占用连接名额数（握手/在线）
	draining        atomic.Bool   // SIGTERM 后进入 drain：拒绝新连接

	userMu         sync.Mutex       // 保护 userConns：单用户名额原子预占（覆盖握手/在线，避免并发 TOCTOU）
	userConns      map[string]int   // userID -> 已占用名额（含正在握手与已在线连接）
	onReject       func()           // 超限/摘流拒绝连接回调（指标）
	onPing         func()           // 服务端 ping 发送成功回调（指标）
	onPushLatency  func(ms float64) // 行情/告警下行端到端延迟观测回调（指标）
	allowedOrigins map[string]struct{}
	originCheck    func(*http.Request) bool

	subMu      sync.Mutex // 串行化 Hub 索引变更与 Redis Subscribe/Unsubscribe，避免最后订阅者断开与新订阅并发乱序
	presenceMu sync.Mutex // 串行化用户连接注册与最后连接断开时的 conn:{uid} 清理

	connMu      sync.Mutex // 保护 activeConns 与 WaitGroup Add（落盘 WS 连接追踪 + 优雅 drain）
	connWG      sync.WaitGroup
	activeConns map[*websocket.Conn]struct{}
}

// defaultOriginCheck 与 gorilla/websocket 默认 CheckOrigin 一致：无 Origin 放行，否则同源。
func defaultOriginCheck(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func NewWSServer(auth Authenticator, subs SubscriptionOps, hub *application.Hub, acker Acker, log *slog.Logger, maxSubs, frameRate int, userVip repository.UserVipStore) *WSServer {
	return &WSServer{
		// WriteBufferPool 复用写缓冲，百万连接下避免每连接常驻 4KB 写缓冲。
		upgrader: websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, WriteBufferPool: &sync.Pool{}},
		auth:     auth, subs: subs, hub: hub, acker: acker, log: log,
		maxSubs: maxSubs, frameRate: frameRate, userVip: userVip,
		maxConnsPerUser: 10,
		readTimeout:     90 * time.Second,
		originCheck:     defaultOriginCheck,
		activeConns:     make(map[*websocket.Conn]struct{}),
	}
}

// WithConnectionLimit 设置单实例最大连接数上限与拒绝回调（docs/13 §一 实时长连接网关）。
func (s *WSServer) WithConnectionLimit(maxConns int, onReject func()) *WSServer {
	s.maxConns = maxConns
	s.onReject = onReject
	return s
}

// WithMaxConnsPerUser 设置单用户最大在线连接数（<=0 不限；超限握手返回 HTTP 429）。
func (s *WSServer) WithMaxConnsPerUser(n int) *WSServer {
	s.maxConnsPerUser = n
	return s
}

// WithAllowedOrigins 设置 Origin 白名单（逗号分隔配置解析后传入；空表示保留默认同源检查）。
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

// WithKeepalive 设置服务端主动 ping 周期与读超时（pong 续期），onPing 统计发送成功 ping。
func (s *WSServer) WithKeepalive(pingInterval, readTimeout time.Duration, onPing func()) *WSServer {
	s.pingInterval = pingInterval
	if readTimeout > 0 {
		s.readTimeout = readTimeout
	}
	s.onPing = onPing
	return s
}

// SetDraining 标记摘流：readyz 由调用方同步置 not-ready，新连接一律 503（已有连接由 drain 帧通知重连）。
func (s *WSServer) SetDraining() { s.draining.Store(true) }

// Draining 是否处于摘流状态。
func (s *WSServer) Draining() bool { return s.draining.Load() }

// ActiveConns 当前占用连接名额数（测试/观测用）。
func (s *WSServer) ActiveConns() int64 { return s.active.Load() }

// Drain 主动向所有活跃 WS 连接发送 Close 帧，并等待连接完成清理（Hub 摘除 + Redis Unsubscribe）
// 直到 ctx 期限。超时后强制关闭剩余连接并再等待一段有界清理窗口。返回仍未清理的连接数。
func (s *WSServer) Drain(ctx context.Context) int {
	s.SetDraining()
	s.connMu.Lock()
	conns := make([]*websocket.Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		conns = append(conns, c)
	}
	s.connMu.Unlock()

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

	// 宽限期内未完成：强制关闭剩余连接，触发 serveConn defer 清理。
	s.connMu.Lock()
	remaining := make([]*websocket.Conn, 0, len(s.activeConns))
	for c := range s.activeConns {
		remaining = append(remaining, c)
	}
	s.connMu.Unlock()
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

// reserve 原子占用一个连接名额；返回 false 表示达到单实例上限。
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

// reserveUser 原子预占一个单用户连接名额；返回 false 表示达到单用户上限。
// 预占发生在 Upgrade/PlanType 读取之前，覆盖整个握手与在线生命周期。
func (s *WSServer) reserveUser(userID string) bool {
	if s.maxConnsPerUser <= 0 {
		return true
	}
	s.userMu.Lock()
	defer s.userMu.Unlock()
	if s.userConns == nil {
		s.userConns = make(map[string]int)
	}
	if s.userConns[userID] >= s.maxConnsPerUser {
		return false
	}
	s.userConns[userID]++
	return true
}

// releaseUser 释放单用户连接名额（握手失败/连接断开的所有路径均需调用）。
func (s *WSServer) releaseUser(userID string) {
	if s.maxConnsPerUser <= 0 {
		return
	}
	s.userMu.Lock()
	defer s.userMu.Unlock()
	if n := s.userConns[userID]; n <= 1 {
		delete(s.userConns, userID)
	} else {
		s.userConns[userID] = n - 1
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

// ServeHTTP 处理 /ws 升级。
func (s *WSServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// 0) 摘流/连接上限：先拒绝避免握手与鉴权开销（SIGTERM 后 readyz 已置 not-ready）
	if s.draining.Load() {
		s.reject(w, "server draining")
		return
	}
	if !s.reserve() {
		s.reject(w, "server connection limit reached")
		return
	}
	defer s.active.Add(-1)

	// 1) 取 token（查询参数或子协议携带）
	token := r.URL.Query().Get("token")
	chosenProto := ""
	if token == "" && len(websocket.Subprotocols(r)) > 0 {
		chosenProto = websocket.Subprotocols(r)[0]
		token = chosenProto
	}

	// 2) Origin 校验必须在消耗一次性票据（GETDEL）之前完成，避免 403 误烧正常票据。
	if !s.checkOrigin(r) {
		http.Error(w, "request origin not allowed", http.StatusForbidden)
		return
	}

	// 3) 业务授权：Upgrade 阶段复核短期 access token；票据走两阶段
	//    （Peek -> reserveUser -> GETDEL），确保 403/429 不消耗一次性 tk_ 票据。
	var userID string
	var err error
	if isTicketToken(token) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "ticket auth requires websocket upgrade", http.StatusUnauthorized)
			return
		}
		if ta, ok := s.auth.(interface {
			PeekTicket(ctx context.Context, token string) (string, error)
			TakeTicket(ctx context.Context, token string) (string, error)
		}); ok {
			peeked, perr := ta.PeekTicket(r.Context(), token)
			if perr == nil {
				if !s.reserveUser(peeked) {
					s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
					return
				}
				taken, terr := ta.TakeTicket(r.Context(), token)
				if terr != nil || taken != peeked {
					s.releaseUser(peeked)
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				userID = taken
				defer s.releaseUser(userID)
			} else if !errors.Is(perr, errTicketPeekUnsupported) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			} else {
				// 兼容仅支持 Take 的旧 TicketStore：单阶段校验后预占名额。
				uid, verr := ta.TakeTicket(r.Context(), token)
				if verr != nil {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				if !s.reserveUser(uid) {
					s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
					return
				}
				userID = uid
				defer s.releaseUser(userID)
			}
		} else {
			userID, err = s.verifyToken(r, token)
			if err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if !s.reserveUser(userID) {
				s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
				return
			}
			defer s.releaseUser(userID)
		}
	} else {
		userID, err = s.verifyToken(r, token)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// 单用户最大连接数限制（WS_GATEWAY_MAX_CONNS_PER_USER，默认 10），超限返回 429。
		// 原子预占名额（先占位再 Upgrade/读 PlanType），失败或断开时通过 defer 释放。
		if !s.reserveUser(userID) {
			s.rejectStatus(w, http.StatusTooManyRequests, "user connection limit reached")
			return
		}
		defer s.releaseUser(userID)
	}

	var respHeader http.Header
	if chosenProto != "" {
		respHeader = http.Header{"Sec-WebSocket-Protocol": []string{chosenProto}}
	}
	conn, err := s.upgrader.Upgrade(w, r, respHeader)
	if err != nil {
		return
	}

	// 追踪所有 Hijack 后的连接：后续 Drain 等待其 Unsubscribe 清理完成。
	s.connMu.Lock()
	if s.draining.Load() {
		s.connMu.Unlock()
		_ = conn.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseGoingAway, "server draining"), time.Now().Add(time.Second))
		_ = conn.Close()
		return
	}
	s.connWG.Add(1)
	s.activeConns[conn] = struct{}{}
	s.connMu.Unlock()
	defer func() {
		s.connMu.Lock()
		delete(s.activeConns, conn)
		s.connMu.Unlock()
		s.connWG.Done()
	}()

	s.serveConn(r.Context(), conn, userID)
}

func (s *WSServer) verifyToken(r *http.Request, token string) (string, error) {
	if ra, ok := s.auth.(interface {
		VerifyTokenRequest(r *http.Request, token string) (string, error)
	}); ok {
		return ra.VerifyTokenRequest(r, token)
	}
	return s.auth.VerifyToken(token)
}

// serveConn 单连接生命周期：读循环（本 goroutine）+ 写循环（独立 goroutine）。
func (s *WSServer) serveConn(ctx context.Context, conn *websocket.Conn, userID string) {
	// B22 建连读取行情权益（Redis user_vip 缓存；未命中按 free，复核器周期兜底）
	planType := domain.PlanFree
	if s.userVip != nil {
		if pt, ok := s.userVip.PlanType(ctx, userID); ok {
			planType = pt
		}
	}
	c := &application.Conn{
		UserID:    userID,
		Subs:      domain.NewSubs(s.maxSubs),
		Quotes:    domain.NewQuoteBuffer(),
		KlineCh:   make(chan []byte, 4),
		KlineSubs: domain.NewKlinePeriods(),
		AlertCh:   make(chan wsproto.AlertPush, 32),
		SysCh:     make(chan wsproto.SysData, 8),
		ErrCh:     make(chan wsproto.ErrorData, 16),
		PongCh:    make(chan struct{}, 1),
		ControlCh: make(chan application.OutFrame, 16),
		Done:      make(chan struct{}),
	}
	c.Ent.Store(domain.NewEntitlement(planType))
	// 建连注册 Hub 与 conn:{uid} 写入同一串行区，避免与最后连接断开清理竞态。
	s.presenceMu.Lock()
	s.hub.Register(c)
	s.presenceMu.Unlock()
	// 建连注册 Hub 后立即写 conn:{uid} -> gatewayId，消除 0–5s 告警路由盲窗
	// （同步写完保证连接断开清理 RemoveConn 不会早于 MarkConn）。
	if marker, ok := s.subs.(interface {
		MarkConn(ctx context.Context, userID string) error
	}); ok {
		mctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := marker.MarkConn(mctx, userID); err != nil {
			s.log.Warn("mark conn failed", "user_id", userID, "err", err)
		}
		cancel()
	}

	writeDone := make(chan struct{})
	go s.writeLoop(conn, c, writeDone)

	// 清理顺序：先关闭连接（唤醒写循环/读循环）→ 等写循环退出 → 摘除 Hub 并按归零 symbol 退订；
	// 与订阅路径共用 subMu，避免最后订阅者 Unsubscribe 与新订阅者 Subscribe 乱序。
	defer func() {
		c.CloseOnceClose()
		_ = conn.Close()
		<-writeDone
		s.subMu.Lock()
		removed := s.hub.Unregister(c)
		if len(removed) > 0 {
			uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.subs.Unsubscribe(uctx, removed...)
			cancel()
		}
		s.subMu.Unlock()
		// 用户最后一个连接断开时清理 conn:{uid} 映射（与 Register 同锁避免并发新连接误删）。
		s.presenceMu.Lock()
		if len(s.hub.UserConns(userID)) == 0 {
			if remover, ok := s.subs.(interface {
				RemoveConn(ctx context.Context, userID string) error
			}); ok {
				rctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				if err := remover.RemoveConn(rctx, userID); err != nil {
					s.log.Warn("remove conn mapping failed", "user_id", userID, "err", err)
				}
				cancel()
			}
		}
		s.presenceMu.Unlock()
	}()
	conn.SetReadLimit(4096)
	readTimeout := s.readTimeout
	if readTimeout <= 0 {
		readTimeout = 90 * time.Second
	}
	_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readTimeout))
	})

	limiter := domain.NewFrameLimiter(s.frameRate)
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.Done:
			return
		default:
		}
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !limiter.Allow(time.Now()) {
			s.log.Warn("frame rate exceeded", "user_id", userID)
			return // 冻结契约：超过帧速率上限关闭连接
		}
		var msg clientMsgFrame
		if err := jsonUnmarshal(data, &msg); err != nil {
			sendWSError(c, 40001, "invalid json frame")
			continue
		}
		switch msg.Type {
		case wsproto.TypePing:
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
			if ts, ok := parsePingClientTS(msg.Data); ok {
				enqueueControl(c, application.OutFrame{Type: wsproto.TypePong, Data: pongData{ClientTS: ts}})
			} else {
				enqueueControl(c, application.OutFrame{Type: wsproto.TypePong})
			}
		case wsproto.TypeSub:
			// 逐个登记实际被 Subs 接纳的 symbol（达上限时部分接纳），Hub 反向索引
			// 与 Subs 精确同步；Redis symgw 索引只登记真实生效的键（避免幽灵路由）
			added := make([]string, 0, len(msg.Symbols))
			for _, sym := range msg.Symbols {
				if !symKeyPattern.MatchString(sym) {
					sendWSError(c, 40001, "invalid symbol: "+sym)
					continue
				}
				if c.Subs.Has(sym) {
					continue
				}
				if !c.Subs.Add(sym) {
					sendWSError(c, 42910, "max subscriptions reached")
					break // 冻结上限已满，后续 symbol 跳过
				}
				added = append(added, sym)
			}
			if len(added) > 0 {
				s.subMu.Lock()
				newly := s.hub.LinkSym(c, added...)
				if len(newly) > 0 {
					if err := s.subs.Subscribe(ctx, newly...); err != nil {
						s.log.Warn("subscribe index failed", "user_id", userID, "err", err)
					}
				}
				s.subMu.Unlock()
				s.log.Info("sub registered", "user_id", userID, "syms", added)
			}
			// channels 订阅（docs/04 §7 B21 启用预埋字段）：kline@<period_min>，quote@3s 为默认行为无需注册
			// B22 权益门控：free 仅 kline@1m，超档 channel 返回错误提示帧；vip 全周期
			ent := c.Ent.Load()
			for _, ch := range msg.Channel {
				if period, ok := parseKlineChannel(ch); ok {
					if n, err := strconv.Atoi(period); err == nil && !ent.KlineAllowed(int32(n)) {
						sendWSError(c, 40310, "kline period denied by plan: "+ch)
						continue // 超档周期（free 的 kline@3m+）拒绝并通知客户端
					}
					c.KlineSubs.Add(period)
					// TOCTOU 二次检查：Add 期间复核器可能已将权益降级为 free，此时立刻回滚。
					if n, err := strconv.Atoi(period); err == nil && !c.Ent.Load().KlineAllowed(int32(n)) {
						c.KlineSubs.Remove(period)
						sendWSError(c, 40310, "kline period denied by plan: "+ch)
					}
				}
			}
			enqueueControl(c, application.OutFrame{Type: typeSubAck, Data: application.SubAck{Action: "subscribe", Count: c.Subs.Len()}})
		case wsproto.TypeUnsub:
			valid := make([]string, 0, len(msg.Symbols))
			for _, sym := range msg.Symbols {
				if symKeyPattern.MatchString(sym) {
					valid = append(valid, sym)
				}
			}
			if len(valid) > 0 {
				s.subMu.Lock()
				c.Subs.Remove(valid...)
				removed := s.hub.UnlinkSym(c, valid...)
				if len(removed) > 0 {
					if err := s.subs.Unsubscribe(ctx, removed...); err != nil {
						s.log.Warn("unsubscribe index failed", "user_id", userID, "err", err)
					}
				}
				s.subMu.Unlock()
			}
			for _, ch := range msg.Channel {
				c.KlineSubs.Remove(klinePeriodOf(ch))
			}
			enqueueControl(c, application.OutFrame{Type: typeSubAck, Data: application.SubAck{Action: "unsubscribe", Count: c.Subs.Len()}})
		case wsproto.TypeAck:
			if msg.DeliveryID != "" {
				if ta, ok := s.acker.(interface {
					AckAsyncWithTrace(deliveryID, userID, traceID string)
				}); ok {
					ta.AckAsyncWithTrace(msg.DeliveryID, c.UserID, obs.TraceFromCtx(ctx))
				} else {
					s.acker.AckAsync(msg.DeliveryID, c.UserID)
				}
			}
		default:
			sendWSError(c, 40001, "unsupported message type: "+msg.Type)
		}
	}
}

// writeLoop 写循环：告警高优先级通道 + 周期行情合并帧（丢旧保新，B22 per-conn 差频）。
func (s *WSServer) writeLoop(conn *websocket.Conn, c *application.Conn, done chan<- struct{}) {
	defer func() {
		c.CloseOnceClose()
		_ = conn.Close()
		close(done)
	}()
	// B22 差频：quote 合并帧周期按权益（free 10s / vip 3s），复核器更新后下轮生效。
	// 复用单 Timer（每轮 Reset）而非 time.After：20 万连接目标下逐轮分配一次性
	// timer 的 GC 压力不可忽略。
	timer := time.NewTimer(c.Ent.Load().QuoteInterval)
	defer timer.Stop()
	var pingC <-chan time.Time
	if s.pingInterval > 0 {
		pt := time.NewTicker(s.pingInterval)
		defer pt.Stop()
		pingC = pt.C
	}
	for {
		select {
		case <-c.Done:
			return
		case f := <-c.ControlCh:
			if !s.write(conn, f.Type, f.Data) {
				return
			}
		case <-c.PongCh:
			if !s.write(conn, wsproto.TypePong, nil) {
				return
			}
		case <-pingC:
			if !s.ping(conn) {
				return
			}
		case sys := <-c.SysCh: // 系统通知（drain 等）
			if !s.write(conn, wsproto.TypeSys, sys) {
				return
			}
		case errFrame := <-c.ErrCh: // 非法帧/越权订阅错误帧（docs/11 §2.3）
			if !s.write(conn, wsproto.TypeError, errFrame) {
				return
			}
		case a := <-c.AlertCh: // 告警优先：独立通道不被行情挤占
			if !s.write(conn, wsproto.TypeAlert, a) {
				return
			}
			s.observePushLatency(a.TS)
		case frame := <-c.KlineCh: // 周期闭合 K 线（预编码 JSON 帧，直接发送）
			if !s.writePreencoded(conn, wsproto.TypeKline, frame) {
				return
			}
		case <-timer.C:
			// 行情定时器仅在自身到期分支重置：任何其他事件都不得推迟/重置行情发送，
			// 否则高频告警/K线事件会饿死行情帧。
			quotes := c.Quotes.Drain()
			if len(quotes) > 0 {
				if !s.write(conn, wsproto.TypeQuote, quotes) {
					return
				}
				for _, q := range quotes {
					s.observePushLatency(q.TS)
				}
			}
			timer.Reset(c.Ent.Load().QuoteInterval)
		}
	}
}

// ping 发送服务端主动 ping 帧（客户端自动回 pong 续期读超时）；仅写循环调用。
func (s *WSServer) ping(conn *websocket.Conn) bool {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := conn.WriteControl(websocket.PingMessage, []byte("ka"), time.Now().Add(10*time.Second)); err != nil {
		return false
	}
	if s.onPing != nil {
		s.onPing()
	}
	return true
}

// observePushLatency 记录行情/告警从事件时间到 WS 下行的端到端延迟（毫秒）。
func (s *WSServer) observePushLatency(tsMs int64) {
	if s.onPushLatency == nil || tsMs <= 0 {
		return
	}
	ms := float64(time.Now().UnixMilli() - tsMs)
	if ms < 0 {
		ms = 0
	}
	s.onPushLatency(ms)
}

func (s *WSServer) write(conn *websocket.Conn, typ string, data any) bool {
	payload, err := wsproto.Encode(typ, data)
	if err != nil {
		return true
	}
	return s.writePreencoded(conn, typ, payload)
}

func (s *WSServer) writePreencoded(conn *websocket.Conn, typ string, payload []byte) bool {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	ok := conn.WriteMessage(websocket.TextMessage, payload) == nil
	if typ == wsproto.TypeAlert {
		s.log.Info("alert frame written", "bytes", len(payload), "ok", ok)
	}
	return ok
}

// typeSubAck 订阅确认帧类型（冻结契约：{"type":"sub_ack","data":{"action":"subscribe","count":N}}）。
const typeSubAck = "sub_ack"

// clientMsgFrame 客户端帧：兼容原 ClientMsg 字段并保留 data 原始载荷（ping client_ts）。
type clientMsgFrame struct {
	wsproto.ClientMsg
	Data json.RawMessage `json:"data,omitempty"`
}

// pongData pong 响应载荷：原样回显 client_ts。
type pongData struct {
	ClientTS json.RawMessage `json:"client_ts"`
}

// parsePingClientTS 提取 ping.data.client_ts 原始 JSON 值；缺失/null 返回 false。
func parsePingClientTS(raw json.RawMessage) (json.RawMessage, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var payload struct {
		ClientTS json.RawMessage `json:"client_ts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false
	}
	ts := payload.ClientTS
	if len(ts) == 0 || strings.TrimSpace(string(ts)) == "null" {
		return nil, false
	}
	return ts, true
}

// enqueueControl 非阻塞排入控制帧（sub_ack/pong），保持同连接有序写出。
func enqueueControl(c *application.Conn, f application.OutFrame) {
	if c == nil || c.ControlCh == nil {
		return
	}
	select {
	case c.ControlCh <- f:
	default:
	}
}

// symKeyPattern 订阅键白名单：market:symbol（market 为大写枚举，symbol 1..32 位安全字符）。
var symKeyPattern = regexp.MustCompile(`^[A-Z0-9_]+:[A-Za-z0-9._-]{1,32}$`)

// klineChannelPeriods channels 命名（docs/04 §7 B21）：kline@<period_min>。
// 值 = 分钟数；未列入枚举的周期返回 false（忽略该 channel）。
var klineChannelPeriods = map[string]int32{
	"kline@1m": 1, "kline@3m": 3, "kline@5m": 5, "kline@15m": 15,
	"kline@30m": 30, "kline@60m": 60, "kline@1d": 1440,
}

func parseKlineChannel(ch string) (string, bool) {
	p, ok := klineChannelPeriods[ch]
	if !ok {
		return "", false
	}
	return strconv.FormatInt(int64(p), 10), true
}

func klinePeriodOf(ch string) string {
	if p, ok := klineChannelPeriods[ch]; ok {
		return strconv.FormatInt(int64(p), 10)
	}
	return ""
}

// sendWSError 非阻塞发送错误帧（通道满时静默丢弃，不阻塞读循环）。
func sendWSError(c *application.Conn, code int, msg string) {
	if c.ErrCh == nil {
		return
	}
	select {
	case c.ErrCh <- wsproto.ErrorData{Code: code, Msg: msg}:
	default:
	}
}
