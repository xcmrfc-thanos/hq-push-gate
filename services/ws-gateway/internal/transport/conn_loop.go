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

	// 锁内仅更新内存 Hub 与分片版本，Redis MarkConn RPC 移至锁外执行并在返回后按版本校验自愈。
	pIdx := StripeIndex(userID)
	s.presenceLocks.Lock(userID)
	s.hub.Register(c)
	s.presenceStripeVer[pIdx]++
	regVer := s.presenceStripeVer[pIdx]
	s.presenceLocks.Unlock(userID)

	if marker, ok := s.subs.(connMarker); ok {
		mctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
		if err := marker.MarkConn(mctx, userID); err != nil && s.log != nil {
			s.log.Warn("mark conn failed", "user_id", userID, "err", err)
		}
		cancel()
		s.reconcilePresenceAfterMark(userID, pIdx, regVer)
	}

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

	// 锁内摘除反向索引并记录分片版本，锁外批量执行 Redis Unsubscribe，完成后按版本自愈竞态。
	var removedBatches []stripeSymBatch
	s.subLocks.ForEachStripe(c.Subs.List(), func(group []string) {
		removed := s.hub.UnlinkSym(c, group...)
		if len(removed) > 0 {
			idx := StripeIndex(group[0])
			s.symStripeVer[idx]++
			removedBatches = append(removedBatches, stripeSymBatch{
				stripeIdx: idx,
				ver:       s.symStripeVer[idx],
				syms:      removed,
			})
		}
	})
	for _, b := range removedBatches {
		uctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
		_ = s.subs.Unsubscribe(uctx, b.syms...)
		cancel()
		s.reconcileSymsAfterUnsub(context.Background(), b)
	}

	// 锁内摘除用户连接并在最后一条连接断开时记录版本，锁外清理 conn:{uid} 并做版本自愈。
	pIdx := StripeIndex(c.UserID)
	s.presenceLocks.Lock(c.UserID)
	s.hub.DetachConn(c)
	isLast := len(s.hub.UserConns(c.UserID)) == 0
	var detachVer uint64
	if isLast {
		s.presenceStripeVer[pIdx]++
		detachVer = s.presenceStripeVer[pIdx]
	}
	s.presenceLocks.Unlock(c.UserID)

	if isLast {
		if remover, ok := s.subs.(connRemover); ok {
			rctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
			if err := remover.RemoveConn(rctx, c.UserID); err != nil && s.log != nil {
				s.log.Warn("remove conn mapping failed", "user_id", c.UserID, "err", err)
			}
			cancel()
			s.reconcilePresenceAfterRemove(c.UserID, pIdx, detachVer)
		}
	}
}

func (s *WSServer) reconcilePresenceAfterMark(userID string, pIdx int, ver uint64) {
	remover, ok := s.subs.(connRemover)
	if !ok {
		return
	}
	s.presenceLocks.Lock(userID)
	needRemove := s.presenceStripeVer[pIdx] != ver && len(s.hub.UserConns(userID)) == 0
	s.presenceLocks.Unlock(userID)
	if needRemove {
		rctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
		if err := remover.RemoveConn(rctx, userID); err != nil && s.log != nil {
			s.log.Warn("reconcile remove conn failed", "user_id", userID, "err", err)
		}
		cancel()
	}
}

func (s *WSServer) reconcilePresenceAfterRemove(userID string, pIdx int, ver uint64) {
	marker, ok := s.subs.(connMarker)
	if !ok {
		return
	}
	s.presenceLocks.Lock(userID)
	needMark := s.presenceStripeVer[pIdx] != ver && len(s.hub.UserConns(userID)) > 0
	s.presenceLocks.Unlock(userID)
	if needMark {
		mctx, cancel := context.WithTimeout(context.Background(), subRPCTimeout)
		if err := marker.MarkConn(mctx, userID); err != nil && s.log != nil {
			s.log.Warn("reconcile mark conn failed", "user_id", userID, "err", err)
		}
		cancel()
	}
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
		// 非阻塞优先派发告警、系统与控制帧，避免高频行情刷新抢占关键帧。
		select {
		case <-c.Done:
			return
		case f := <-c.ControlCh:
			if !s.write(conn, f.Type, f.Data) {
				return
			}
			continue
		case sys := <-c.SysCh:
			if !s.write(conn, wsproto.TypeSys, sys) {
				return
			}
			continue
		case a := <-c.AlertCh:
			if !s.write(conn, wsproto.TypeAlert, a) {
				return
			}
			s.observePushLatency(a.TS)
			continue
		default:
		}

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
				var oldestTS int64
				for _, q := range quotes {
					if q.TS > 0 && (oldestTS == 0 || q.TS < oldestTS) {
						oldestTS = q.TS
					}
				}
				if oldestTS > 0 {
					nowMs := time.Now().UnixMilli()
					s.observePushLatencyAt(nowMs, oldestTS)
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
	s.observePushLatencyAt(time.Now().UnixMilli(), tsMs)
}

func (s *WSServer) observePushLatencyAt(nowMs, tsMs int64) {
	if s.onPushLatency == nil || tsMs <= 0 {
		return
	}
	ms := float64(nowMs - tsMs)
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
