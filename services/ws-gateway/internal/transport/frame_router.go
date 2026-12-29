package transport

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/ws-gateway/internal/application"
)

const (
	typeSubAck    = "sub_ack"
	subRPCTimeout = 2 * time.Second
)

// FrameContext 单条上行客户端帧的命令处理上下文。
type FrameContext struct {
	Ctx         context.Context
	Conn        *websocket.Conn
	Client      *application.Conn
	Msg         *clientMsgFrame
	ReadTimeout time.Duration
}

// FrameHandler 客户端上行帧命令处理函数。
type FrameHandler func(fc *FrameContext)

// FrameRouter 基于命令映射表的客户端帧路由器（分派 sub / unsub / ping / ack）。
type FrameRouter struct {
	handlers  map[string]FrameHandler
	onUnknown FrameHandler
}

// NewFrameRouter 创建客户端帧路由器；onUnknown 处理未注册的消息类型。
func NewFrameRouter(onUnknown FrameHandler) *FrameRouter {
	return &FrameRouter{
		handlers:  make(map[string]FrameHandler, 4),
		onUnknown: onUnknown,
	}
}

// Register 注册指定消息类型的命令处理函数。
func (r *FrameRouter) Register(msgType string, h FrameHandler) {
	r.handlers[msgType] = h
}

// Dispatch 按消息类型分派至对应命令处理器。
func (r *FrameRouter) Dispatch(fc *FrameContext) {
	if h, ok := r.handlers[fc.Msg.Type]; ok {
		h(fc)
		return
	}
	if r.onUnknown != nil {
		r.onUnknown(fc)
	}
}

type clientMsgFrame struct {
	wsproto.ClientMsg
	Data json.RawMessage `json:"data,omitempty"`
}

type pongData struct {
	ClientTS json.RawMessage `json:"client_ts"`
}

func (s *WSServer) newFrameRouter() *FrameRouter {
	r := NewFrameRouter(func(fc *FrameContext) {
		sendWSError(fc.Client, 40001, "unsupported message type: "+fc.Msg.Type)
	})
	r.Register(wsproto.TypePing, s.handlePing)
	r.Register(wsproto.TypeSub, s.handleSub)
	r.Register(wsproto.TypeUnsub, s.handleUnsub)
	r.Register(wsproto.TypeAck, s.handleAck)
	return r
}

func (s *WSServer) handlePing(fc *FrameContext) {
	_ = fc.Conn.SetReadDeadline(time.Now().Add(fc.ReadTimeout))
	if ts, ok := parsePingClientTS(fc.Msg.Data); ok {
		enqueueControl(fc.Client, application.OutFrame{Type: wsproto.TypePong, Data: pongData{ClientTS: ts}})
		return
	}
	enqueueControl(fc.Client, application.OutFrame{Type: wsproto.TypePong})
}

type stripeSymBatch struct {
	stripeIdx int
	ver       uint64
	syms      []string
}

func (s *WSServer) handleSub(fc *FrameContext) {
	c := fc.Client
	added := make([]string, 0, len(fc.Msg.Symbols))
	for _, sym := range fc.Msg.Symbols {
		if !symKeyPattern.MatchString(sym) {
			sendWSError(c, 40001, "invalid symbol: "+sym)
			continue
		}
		if c.Subs.Has(sym) {
			continue
		}
		if !c.Subs.Add(sym) {
			sendWSError(c, 42910, "max subscriptions reached")
			break
		}
		added = append(added, sym)
	}
	if len(added) > 0 {
		var batches []stripeSymBatch
		s.subLocks.ForEachStripe(added, func(group []string) {
			newly := s.hub.LinkSym(c, group...)
			if len(newly) > 0 {
				idx := StripeIndex(group[0])
				s.symStripeVer[idx]++
				batches = append(batches, stripeSymBatch{
					stripeIdx: idx,
					ver:       s.symStripeVer[idx],
					syms:      newly,
				})
			}
		})
		for _, b := range batches {
			sctx, cancel := context.WithTimeout(fc.Ctx, subRPCTimeout)
			err := s.subs.Subscribe(sctx, b.syms...)
			cancel()
			if err != nil && s.log != nil {
				s.log.Warn("subscribe index failed", "user_id", c.UserID, "err", err)
			}
			s.reconcileSymsAfterSub(fc.Ctx, b)
		}
		if s.log != nil {
			s.log.Info("sub registered", "user_id", c.UserID, "syms", added)
		}
	}
	ent := c.Ent.Load()
	for _, ch := range fc.Msg.Channel {
		if period, ok := parseKlineChannel(ch); ok {
			if n, err := strconv.Atoi(period); err == nil && !ent.KlineAllowed(int32(n)) {
				sendWSError(c, 40310, "kline period denied by plan: "+ch)
				continue
			}
			c.KlineSubs.Add(period)
			if n, err := strconv.Atoi(period); err == nil && !c.Ent.Load().KlineAllowed(int32(n)) {
				c.KlineSubs.Remove(period)
				sendWSError(c, 40310, "kline period denied by plan: "+ch)
			}
		}
	}
	enqueueControl(c, application.OutFrame{
		Type: typeSubAck,
		Data: application.SubAck{Action: "subscribe", Count: c.Subs.Len()},
	})
}

func (s *WSServer) handleUnsub(fc *FrameContext) {
	c := fc.Client
	valid := make([]string, 0, len(fc.Msg.Symbols))
	for _, sym := range fc.Msg.Symbols {
		if symKeyPattern.MatchString(sym) {
			valid = append(valid, sym)
		}
	}
	if len(valid) > 0 {
		var batches []stripeSymBatch
		s.subLocks.ForEachStripe(valid, func(group []string) {
			c.Subs.Remove(group...)
			removed := s.hub.UnlinkSym(c, group...)
			if len(removed) > 0 {
				idx := StripeIndex(group[0])
				s.symStripeVer[idx]++
				batches = append(batches, stripeSymBatch{
					stripeIdx: idx,
					ver:       s.symStripeVer[idx],
					syms:      removed,
				})
			}
		})
		for _, b := range batches {
			uctx, cancel := context.WithTimeout(fc.Ctx, subRPCTimeout)
			err := s.subs.Unsubscribe(uctx, b.syms...)
			cancel()
			if err != nil && s.log != nil {
				s.log.Warn("unsubscribe index failed", "user_id", c.UserID, "err", err)
			}
			s.reconcileSymsAfterUnsub(fc.Ctx, b)
		}
	}
	for _, ch := range fc.Msg.Channel {
		if p := klinePeriodOf(ch); p != "" {
			c.KlineSubs.Remove(p)
		}
	}
	enqueueControl(c, application.OutFrame{
		Type: typeSubAck,
		Data: application.SubAck{Action: "unsubscribe", Count: c.Subs.Len()},
	})
}

func (s *WSServer) reconcileSymsAfterSub(ctx context.Context, b stripeSymBatch) {
	s.subLocks.stripes[b.stripeIdx].Lock()
	var stale []string
	if s.symStripeVer[b.stripeIdx] != b.ver {
		for _, sym := range b.syms {
			if !s.hub.HasSym(sym) {
				stale = append(stale, sym)
			}
		}
	}
	s.subLocks.stripes[b.stripeIdx].Unlock()
	if len(stale) > 0 {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), subRPCTimeout)
		if err := s.subs.Unsubscribe(uctx, stale...); err != nil && s.log != nil {
			s.log.Warn("reconcile unsubscribe index failed", "syms", stale, "err", err)
		}
		cancel()
	}
}

func (s *WSServer) reconcileSymsAfterUnsub(ctx context.Context, b stripeSymBatch) {
	s.subLocks.stripes[b.stripeIdx].Lock()
	var active []string
	if s.symStripeVer[b.stripeIdx] != b.ver {
		for _, sym := range b.syms {
			if s.hub.HasSym(sym) {
				active = append(active, sym)
			}
		}
	}
	s.subLocks.stripes[b.stripeIdx].Unlock()
	if len(active) > 0 {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), subRPCTimeout)
		if err := s.subs.Subscribe(sctx, active...); err != nil && s.log != nil {
			s.log.Warn("reconcile subscribe index failed", "syms", active, "err", err)
		}
		cancel()
	}
}

func (s *WSServer) handleAck(fc *FrameContext) {
	if fc.Msg.DeliveryID == "" {
		return
	}
	if ta, ok := s.acker.(interface {
		AckAsyncWithTrace(deliveryID, userID, traceID string)
	}); ok {
		ta.AckAsyncWithTrace(fc.Msg.DeliveryID, fc.Client.UserID, obs.TraceFromCtx(fc.Ctx))
		return
	}
	s.acker.AckAsync(fc.Msg.DeliveryID, fc.Client.UserID)
}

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

func enqueueControl(c *application.Conn, f application.OutFrame) {
	if c == nil || c.ControlCh == nil {
		return
	}
	select {
	case c.ControlCh <- f:
	default:
	}
}

var symKeyPattern = regexp.MustCompile(`^[A-Z0-9_]+:[A-Za-z0-9._-]{1,32}$`)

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

func sendWSError(c *application.Conn, code int, msg string) {
	if c.ErrCh == nil {
		return
	}
	select {
	case c.ErrCh <- wsproto.ErrorData{Code: code, Msg: msg}:
	default:
	}
}
