// Package transport WebSocket 接入层：Upgrade 复核 JWT、订阅/ACK 协议、读写循环。
package transport

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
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
	if len(token) > 3 && token[:3] == "tk_" {
		if !websocket.IsWebSocketUpgrade(r) {
			return "", errors.New("ticket auth requires websocket upgrade")
		}
		if a.store == nil {
			return "", errors.New("ticket auth unavailable")
		}
		uid, ok := a.store.Take(r.Context(), token)
		if !ok {
			return "", errors.New("invalid or expired ticket")
		}
		return uid, nil
	}
	return a.inner.VerifyToken(token)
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

	userMu         sync.Mutex     // 保护 userConns：单用户名额原子预占（覆盖握手/在线，避免并发 TOCTOU）
	userConns      map[string]int // userID -> 已占用名额（含正在握手与已在线连接）
	onReject       func()         // 超限/摘流拒绝连接回调（指标）
	onPing         func()         // 服务端 ping 发送成功回调（指标）
	allowedOrigins map[string]struct{}
}

func NewWSServer(auth Authenticator, subs SubscriptionOps, hub *application.Hub, acker Acker, log *slog.Logger, maxSubs, frameRate int, userVip repository.UserVipStore) *WSServer {
	return &WSServer{
		// WriteBufferPool 复用写缓冲，百万连接下避免每连接常驻 4KB 写缓冲。
		upgrader: websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, WriteBufferPool: &sync.Pool{}},
		auth:     auth, subs: subs, hub: hub, acker: acker, log: log,
		maxSubs: maxSubs, frameRate: frameRate, userVip: userVip,
		maxConnsPerUser: 10,
		readTimeout:     90 * time.Second,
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
		s.upgrader.CheckOrigin = func(r *http.Request) bool {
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
	}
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

	// 1) 业务授权：Upgrade 阶段复核短期 access token（查询参数或子协议携带）
	token := r.URL.Query().Get("token")
	chosenProto := ""
	if token == "" && len(websocket.Subprotocols(r)) > 0 {
		chosenProto = websocket.Subprotocols(r)[0]
		token = chosenProto
	}
	var userID string
	var err error
	if ra, ok := s.auth.(interface {
		VerifyTokenRequest(r *http.Request, token string) (string, error)
	}); ok {
		userID, err = ra.VerifyTokenRequest(r, token)
	} else {
		userID, err = s.auth.VerifyToken(token)
	}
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
	var respHeader http.Header
	if chosenProto != "" {
		respHeader = http.Header{"Sec-WebSocket-Protocol": []string{chosenProto}}
	}
	conn, err := s.upgrader.Upgrade(w, r, respHeader)
	if err != nil {
		return
	}
	s.serveConn(r.Context(), conn, userID)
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
		Done:      make(chan struct{}),
	}
	c.Ent.Store(domain.NewEntitlement(planType))
	s.hub.Register(c)
	// 建连注册 Hub 后立即异步写 conn:{uid} -> gatewayId，消除 0–5s 告警路由盲窗。
	if marker, ok := s.subs.(interface {
		MarkConn(ctx context.Context, userID string) error
	}); ok {
		go func() {
			mctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = marker.MarkConn(mctx, userID)
		}()
	}

	writeDone := make(chan struct{})
	go s.writeLoop(conn, c, writeDone)

	// 清理顺序：先关闭连接（唤醒写循环/读循环）→ 等写循环退出 → 摘除 Hub 并按归零 symbol 退订。
	defer func() {
		c.CloseOnceClose()
		_ = conn.Close()
		<-writeDone
		removed := s.hub.Unregister(c)
		if len(removed) > 0 {
			uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = s.subs.Unsubscribe(uctx, removed...)
			cancel()
		}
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
		var msg wsproto.ClientMsg
		if err := jsonUnmarshal(data, &msg); err != nil {
			sendWSError(c, 40001, "invalid json frame")
			continue
		}
		switch msg.Type {
		case wsproto.TypePing:
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
			select {
			case c.PongCh <- struct{}{}:
			default:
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
				newly := s.hub.LinkSym(c, added...)
				if len(newly) > 0 {
					_ = s.subs.Subscribe(ctx, newly...)
				}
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
		case wsproto.TypeUnsub:
			valid := make([]string, 0, len(msg.Symbols))
			for _, sym := range msg.Symbols {
				if symKeyPattern.MatchString(sym) {
					valid = append(valid, sym)
				}
			}
			if len(valid) > 0 {
				c.Subs.Remove(valid...)
				removed := s.hub.UnlinkSym(c, valid...)
				if len(removed) > 0 {
					_ = s.subs.Unsubscribe(ctx, removed...)
				}
			}
			for _, ch := range msg.Channel {
				c.KlineSubs.Remove(klinePeriodOf(ch))
			}
		case wsproto.TypeAck:
			if msg.DeliveryID != "" {
				s.acker.AckAsync(msg.DeliveryID, c.UserID)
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
		case frame := <-c.KlineCh: // 周期闭合 K 线（预编码 JSON 帧，直接发送）
			if !s.writePreencoded(conn, wsproto.TypeKline, frame) {
				return
			}
		case <-timer.C:
			// 行情定时器仅在自身到期分支重置：任何其他事件都不得推迟/重置行情发送，
			// 否则高频告警/K线事件会饿死行情帧。
			quotes := c.Quotes.Drain()
			if len(quotes) > 0 && !s.write(conn, wsproto.TypeQuote, quotes) {
				return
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
