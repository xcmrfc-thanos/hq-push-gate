package transport

import (
	"context"
	"encoding/json"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
	"github.com/hqpush/gate/services/ws-gateway/internal/domain"
)

type connMarker interface {
	MarkConn(ctx context.Context, userID string) error
}

type connRemover interface {
	RemoveConn(ctx context.Context, userID string) error
}

func (s *WSServer) serveConn(ctx context.Context, conn *websocket.Conn, userID string) {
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
		ControlCh: make(chan application.OutFrame, 16),
		Done:      make(chan struct{}),
	}
	c.Ent.Store(domain.NewEntitlement(planType))

	// 注册 Hub 与写 conn:{uid} 置于同一用户分片锁内，避免与并发最后连接断开清理竞态。
	s.presenceLocks.Lock(userID)
	s.hub.Register(c)
	if marker, ok := s.subs.(connMarker); ok {
		mctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
		if err := marker.MarkConn(mctx, userID); err != nil && s.log != nil {
			s.log.Warn("mark conn failed", "user_id", userID, "err", err)
		}
		cancel()
	}
	s.presenceLocks.Unlock(userID)

	writeDone := make(chan struct{})
	go s.writeLoop(conn, c, writeDone)

	defer s.cleanupConn(conn, c, writeDone)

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
			if s.log != nil {
				s.log.Warn("frame rate exceeded", "user_id", userID)
			}
			return
		}
		var msg clientMsgFrame
		if err := json.Unmarshal(data, &msg); err != nil {
			sendWSError(c, 40001, "invalid json frame")
			continue
		}
		s.router.Dispatch(&FrameContext{
			Ctx:         ctx,
			Conn:        conn,
			Client:      c,
			Msg:         &msg,
			ReadTimeout: readTimeout,
		})
	}
}

func (s *WSServer) cleanupConn(conn *websocket.Conn, c *application.Conn, writeDone <-chan struct{}) {
	c.CloseOnceClose()
	_ = conn.Close()
	<-writeDone

	// 按 symbol 分片锁摘除反向索引并同步 Redis Unsubscribe（与新订阅按同分片串行化）。
	s.subLocks.ForEachStripe(c.Subs.List(), func(group []string) {
		removed := s.hub.UnlinkSym(c, group...)
		if len(removed) > 0 {
			uctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
			_ = s.subs.Unsubscribe(uctx, removed...)
			cancel()
		}
	})

	// 在用户分片锁内摘除用户连接并在最后一条连接断开时原子清理 conn:{uid}。
	s.presenceLocks.Lock(c.UserID)
	s.hub.DetachConn(c)
	if len(s.hub.UserConns(c.UserID)) == 0 {
		if remover, ok := s.subs.(connRemover); ok {
			rctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
			if err := remover.RemoveConn(rctx, c.UserID); err != nil && s.log != nil {
				s.log.Warn("remove conn mapping failed", "user_id", c.UserID, "err", err)
			}
			cancel()
		}
	}
	s.presenceLocks.Unlock(c.UserID)
}

func (s *WSServer) writeLoop(conn *websocket.Conn, c *application.Conn, done chan<- struct{}) {
	defer func() {
		c.CloseOnceClose()
		_ = conn.Close()
		close(done)
	}()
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
		case <-pingC:
			if !s.ping(conn) {
				return
			}
		case sys := <-c.SysCh:
			if !s.write(conn, wsproto.TypeSys, sys) {
				return
			}
		case errFrame := <-c.ErrCh:
			if !s.write(conn, wsproto.TypeError, errFrame) {
				return
			}
		case a := <-c.AlertCh:
			if !s.write(conn, wsproto.TypeAlert, a) {
				return
			}
			s.observePushLatency(a.TS)
		case frame := <-c.KlineCh:
			if !s.writePreencoded(conn, wsproto.TypeKline, frame) {
				return
			}
		case <-timer.C:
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
	if typ == wsproto.TypeAlert && s.log != nil {
		s.log.Info("alert frame written", "bytes", len(payload), "ok", ok)
	}
	return ok
}
