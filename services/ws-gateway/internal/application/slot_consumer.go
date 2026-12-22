package application

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/contract/wsproto"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
)

// SlotSink 槽位消息出口：由 Hub 处理（行情分发、告警投递）。
type SlotSink interface {
	DispatchQuote(symKey string, q wsproto.QuotePush) int
	DeliverAlert(userID string, a wsproto.AlertPush) bool
	DispatchKline(symKey string, periodMin int32, k wsproto.KlinePush) int
	DispatchKlineFrame(symKey string, periodMin int32, frame []byte) int
}

// SlotConsumer 手动消费本实例租约持有的 ws_push 分区；
// offset 提交到 Redis（at-least-once），消息按 gateway_id fencing 过滤旧实例残留。
type SlotConsumer struct {
	brokers []string
	slot    uint32
	selfID  string
	rdb     RedisOffsetStore
	sink    SlotSink
	log     *slog.Logger

	staleSkipped func()
	quotesSent   func(n int)
	alertsSent   func()
	klinesSent   func(n int)

	leaseGuard     func(ctx context.Context, slot uint32) bool
	lastLeaseCheck time.Time
	leaseValid     bool

	fencingToken func(slot uint32) (int64, bool)
}

// RedisOffsetStore 分区 offset 存取（提交需带 fencing 校验）。
type RedisOffsetStore interface {
	GetSlotOffset(ctx context.Context, slot uint32) (int64, bool, error)
	SetSlotOffset(ctx context.Context, slot uint32, offset int64) error
	SetSlotOffsetFenced(ctx context.Context, slot uint32, gatewayID string, fencing int64, offset int64) error
}

func NewSlotConsumer(brokers []string, slot uint32, selfID string, rdb RedisOffsetStore, sink SlotSink, log *slog.Logger) *SlotConsumer {
	return &SlotConsumer{
		brokers: brokers, slot: slot, selfID: selfID, rdb: rdb, sink: sink, log: log,
	}
}

// WithMetrics 注入指标回调。
func (c *SlotConsumer) WithMetrics(staleSkipped func(), quotesSent func(int), alertsSent func(),
	klinesSent func(n int)) *SlotConsumer {
	c.staleSkipped, c.quotesSent, c.alertsSent, c.klinesSent = staleSkipped, quotesSent, alertsSent, klinesSent
	return c
}

// WithLeaseGuard 注入租约归属校验（消费侧 fencing）：每 1s 最多校验一次 Redis 当前租约，
// 租约已迁移/过期时过滤消息，避免 OnLose 回调前旧实例继续投递。
func (c *SlotConsumer) WithLeaseGuard(fn func(ctx context.Context, slot uint32) bool) *SlotConsumer {
	c.leaseGuard = fn
	return c
}

// WithFencingToken 注入当前槽位 fencing token 读取器（offset 提交带 fencing 校验）。
func (c *SlotConsumer) WithFencingToken(fn func(slot uint32) (int64, bool)) *SlotConsumer {
	c.fencingToken = fn
	return c
}

func (c *SlotConsumer) leaseStillValid(ctx context.Context) bool {
	if c.leaseGuard == nil {
		return true
	}
	if !c.lastLeaseCheck.IsZero() && time.Since(c.lastLeaseCheck) < time.Second {
		return c.leaseValid
	}
	c.leaseValid = c.leaseGuard(ctx, c.slot)
	c.lastLeaseCheck = time.Now()
	return c.leaseValid
}

// commitEvery 行情/K线消息的 offset 提交节流阈值（条数）。
// 行情丢旧保新、K线按周期覆盖，崩溃回放 ≤N 条无害；告警不受节流（即时提交，
// 避免重启后整批重投造成客户端重复推送）。
const commitEvery = 1024

// Run 阻塞消费直到 ctx 取消。
func (c *SlotConsumer) Run(ctx context.Context) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers:   c.brokers,
		Topic:     contract.TopicWsPush,
		Partition: int(c.slot),
		MinBytes:  1,
		MaxBytes:  10e6,
		MaxWait:   100 * time.Millisecond,
	})
	defer reader.Close()

	startOffset, ok := c.loadStartOffset(ctx)
	if !ok {
		return
	}
	// 必须确认起始 offset 设置成功：首次接入（无 offset）从最新开始，失败时退避重试直到成功，
	// 禁止吞错后按 kafka.Reader 默认 offset 回放 1h 历史消息。
	if !c.applyStartOffset(ctx, reader, startOffset) {
		return
	}

	var lastCommitted int64 = -1
	var pending int64 = -1
	flush := func(fctx context.Context, offset int64) {
		lastCommitted = c.commitOffset(fctx, offset, lastCommitted)
	}
	backoff := 100 * time.Millisecond
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				// 退出冲刷：重启续读不回放大段行情（ctx 已取消，换独立短超时 context）
				fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				flush(fctx, pending)
				cancel()
				return
			}
			if errors.Is(err, kafka.OffsetOutOfRange) {
				c.log.Warn("slot offset out of range, resetting to latest", "slot", c.slot, "err", err)
				if serr := reader.SetOffset(kafka.LastOffset); serr != nil {
					c.log.Error("reset slot offset failed", "slot", c.slot, "err", serr)
				}
				backoff = 100 * time.Millisecond
				continue
			}
			c.log.Error("fetch ws_push failed", "slot", c.slot, "err", err, "backoff", backoff)
			select {
			case <-ctx.Done():
				fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				flush(fctx, pending)
				cancel()
				return
			case <-time.After(backoff):
			}
			if backoff < 2*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 100 * time.Millisecond
		if !c.leaseStillValid(ctx) {
			// 失租：不推进 pending、不提交 offset（避免旧实例覆盖继任者进度）
			if c.staleSkipped != nil {
				c.staleSkipped()
			}
			continue
		}
		isAlert := c.handle(ctx, m)
		pending = m.Offset + 1
		if isAlert || pending-lastCommitted >= commitEvery {
			flush(ctx, pending) // 告警即时提交；行情/K线节流提交（幂等消费 + 重启续读）
		}
	}
}

// offsetSetter kafka.Reader.SetOffset 的最小接口（便于单测注入失败）。
type offsetSetter interface {
	SetOffset(offset int64) error
}

// applyStartOffset 设置起始 offset，失败按退避重试直到成功或 ctx 取消。
// 返回 false 表示 ctx 已取消、无法安全开始消费。
func (c *SlotConsumer) applyStartOffset(ctx context.Context, setter offsetSetter, offset int64) bool {
	backoff := 100 * time.Millisecond
	for {
		err := setter.SetOffset(offset)
		if err == nil {
			return true
		}
		if c.log != nil {
			c.log.Error("set slot start offset failed, retrying", "slot", c.slot, "offset", offset, "err", err, "backoff", backoff)
		}
		if ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(backoff):
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

// commitOffset 带 fencing 校验提交 offset；仅在 SetSlotOffsetFenced 成功后更新 lastCommitted。
// 失租（fencing token 不存在或租约不匹配）时不提交、不推进 lastCommitted。
func (c *SlotConsumer) commitOffset(ctx context.Context, offset, lastCommitted int64) int64 {
	if offset < 0 || offset == lastCommitted {
		return lastCommitted
	}
	fencing := int64(0)
	if c.fencingToken != nil {
		tok, ok := c.fencingToken(c.slot)
		if !ok {
			if c.log != nil {
				c.log.Warn("skip offset commit: lease not held", "slot", c.slot, "offset", offset)
			}
			return lastCommitted
		}
		fencing = tok
	}
	if err := c.rdb.SetSlotOffsetFenced(ctx, c.slot, c.selfID, fencing, offset); err != nil {
		if c.log != nil {
			c.log.Error("commit slot offset failed", "slot", c.slot, "offset", offset, "err", err)
		}
		return lastCommitted
	}
	return offset
}

// loadStartOffset 读取已提交 offset；Redis 错误时退避重试，不静默跳到 LastOffset。
func (c *SlotConsumer) loadStartOffset(ctx context.Context) (int64, bool) {
	backoff := 100 * time.Millisecond
	for {
		off, ok, err := c.rdb.GetSlotOffset(ctx, c.slot)
		if err == nil {
			if ok {
				return off, true
			}
			return kafka.LastOffset, true
		}
		if ctx.Err() != nil {
			return 0, false
		}
		c.log.Error("read slot offset failed, retrying", "slot", c.slot, "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return 0, false
		case <-time.After(backoff):
		}
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
}

// handle 处理单条 ws_push 消息；返回该消息是否为告警帧（offset 提交策略用）。
func (c *SlotConsumer) handle(ctx context.Context, m kafka.Message) bool {
	if !c.leaseStillValid(ctx) {
		if c.staleSkipped != nil {
			c.staleSkipped()
		}
		return false
	}
	var msg hqv1.WsPushMsg
	if err := proto.Unmarshal(m.Value, &msg); err != nil {
		// trace 贯穿：ws_push 消息头 x-trace-id 关联 notify/quote-push 链路日志
		obs.LoggerWithTrace(kafkax.ContextWithTrace(ctx, m), c.log).
			Error("bad ws_push payload", "slot", c.slot, "err", err)
		return false
	}
	// fencing：非本实例的消息直接丢弃（槽位租约切换期间的旧实例残留）
	if msg.GatewayId != c.selfID || msg.GatewaySlot != c.slot {
		if c.staleSkipped != nil {
			c.staleSkipped()
		}
		return false
	}
	switch p := msg.Payload.(type) {
	case *hqv1.WsPushMsg_Quotes:
		for _, t := range p.Quotes.Ticks {
			q := wsproto.QuotePush{
				Symbol: t.Market.String() + ":" + t.Symbol,
				Last:   t.LastPrice,
				Pct:    pct(t.LastPrice, t.PreClose),
				Vol:    t.Volume,
				TS:     t.TimestampMs,
			}
			if n := c.sink.DispatchQuote(q.Symbol, q); n > 0 && c.quotesSent != nil {
				c.quotesSent(n)
			}
		}
		return false
	case *hqv1.WsPushMsg_Kline:
		k := wsproto.KlinePush{
			Symbol:  p.Kline.Market.String() + ":" + p.Kline.Symbol,
			Period:  p.Kline.PeriodMin,
			BeginTS: p.Kline.BeginTsMs,
			Open:    p.Kline.Open,
			High:    p.Kline.High,
			Low:     p.Kline.Low,
			Close:   p.Kline.Close,
			Volume:  p.Kline.Volume,
			Amount:  p.Kline.Amount,
		}
		// 广播前预编码一次 JSON 帧，各订阅连接直接发送同一 []byte（避免 per-conn 重复 Marshal）。
		frame, err := wsproto.Encode(wsproto.TypeKline, k)
		if err != nil {
			c.log.Error("encode kline frame failed", "slot", c.slot, "err", err)
			return false
		}
		if n := c.sink.DispatchKlineFrame(k.Symbol, p.Kline.PeriodMin, frame); n > 0 && c.klinesSent != nil {
			c.klinesSent(n)
		}
		return false
	case *hqv1.WsPushMsg_Alert:
		traceCtx := kafkax.ContextWithTrace(ctx, m)
		if obs.TraceFromCtx(traceCtx) == "" && msg.GetTraceId() != "" {
			traceCtx = obs.WithTrace(traceCtx, msg.GetTraceId())
		}
		a := wsproto.AlertPush{
			DeliveryID: p.Alert.DeliveryId,
			EventID:    p.Alert.EventId,
			RuleID:     ruleFromEventID(p.Alert.EventId),
			Symbol:     p.Alert.Market.String() + ":" + p.Alert.Symbol,
			Title:      p.Alert.Title,
			Detail:     p.Alert.DetailJson,
			TS:         p.Alert.TriggerTs,
		}
		delivered := c.sink.DeliverAlert(p.Alert.UserId, a)
		obs.LoggerWithTrace(traceCtx, c.log).Info("alert consumed from ws_push", "user_id", p.Alert.UserId,
			"rule_id", a.RuleID, "delivery_id", a.DeliveryID, "delivered", delivered)
		if delivered && c.alertsSent != nil {
			c.alertsSent()
		}
		return true
	}
	return false
}

func pct(last, preClose float64) float64 {
	if preClose <= 0 {
		return 0
	}
	return math.Round((last-preClose)/preClose*10000) / 100
}

// ruleFromEventID 从 event_id（r{rule}-v{ver}-w{win}）解析规则 ID；
// AlertDelivery 契约不携带 rule_id（docs/04 §1），WS 协议的 ruleId 由 event_id 还原。
func ruleFromEventID(eventID string) string {
	// 格式：r{uuid-v7}-v{version}-w{window}；UUID 自身含 "-"，用 "-v" 定位分隔。
	if !strings.HasPrefix(eventID, "r") {
		return ""
	}
	rest := eventID[1:]
	end := strings.Index(rest, "-v")
	if end <= 0 {
		return ""
	}
	return rest[:end]
}
