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

// SlotSink 槽位消息分发出口（由 Hub 实现）。
type SlotSink interface {
	DispatchQuote(symKey string, q wsproto.QuotePush) int
	DeliverAlert(userID string, a wsproto.AlertPush) bool
	DispatchKlineFrame(symKey string, periodMin int32, frame []byte) int
}

// RedisOffsetStore 分区消费 offset 持久化端口（提交必须经过 fencing 校验）。
type RedisOffsetStore interface {
	GetSlotOffset(ctx context.Context, slot uint32) (int64, bool, error)
	SetSlotOffset(ctx context.Context, slot uint32, offset int64) error
	SetSlotOffsetFenced(ctx context.Context, slot uint32, gatewayID string, fencing int64, offset int64) error
}

// SlotConsumer 消费本实例租约持有的 ws_push 分区，offset 经 fencing 校验持久化至 Redis。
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

// NewSlotConsumer 创建指定槽位的 ws_push 分区消费者。
func NewSlotConsumer(brokers []string, slot uint32, selfID string, rdb RedisOffsetStore, sink SlotSink, log *slog.Logger) *SlotConsumer {
	return &SlotConsumer{
		brokers: brokers, slot: slot, selfID: selfID, rdb: rdb, sink: sink, log: log,
	}
}

// WithMetrics 注入消息分发与旧消息过滤指标回调。
func (c *SlotConsumer) WithMetrics(staleSkipped func(), quotesSent func(int), alertsSent func(), klinesSent func(int)) *SlotConsumer {
	c.staleSkipped, c.quotesSent, c.alertsSent, c.klinesSent = staleSkipped, quotesSent, alertsSent, klinesSent
	return c
}

// WithLeaseGuard 注入消费侧租约校验回调（最多每秒校验一次 Redis 当前租约）。
func (c *SlotConsumer) WithLeaseGuard(fn func(ctx context.Context, slot uint32) bool) *SlotConsumer {
	c.leaseGuard = fn
	return c
}

// WithFencingToken 注入当前槽位 fencing_token 读取函数（供 offset 提交校验）。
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

const commitEvery = 1024

// Run 阻塞消费分区消息直到 ctx 取消，退出前冲刷未提交 offset。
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
	if !ok || !c.applyStartOffset(ctx, reader, startOffset) {
		return
	}

	var lastCommitted int64 = -1
	var pending int64 = -1
	flush := func(fctx context.Context, offset int64) {
		lastCommitted = c.commitOffset(fctx, offset, lastCommitted)
	}
	flushOnExit := func() {
		fctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		flush(fctx, pending)
		cancel()
	}
	backoff := 100 * time.Millisecond
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				flushOnExit()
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
			if !sleepBackoff(ctx, &backoff) {
				flushOnExit()
				return
			}
			continue
		}
		backoff = 100 * time.Millisecond
		if !c.leaseStillValid(ctx) {
			if c.staleSkipped != nil {
				c.staleSkipped()
			}
			continue
		}
		isAlert := c.handle(ctx, m)
		pending = m.Offset + 1
		if isAlert || pending-lastCommitted >= commitEvery {
			flush(ctx, pending)
		}
	}
}

type offsetSetter interface {
	SetOffset(offset int64) error
}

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
		if !sleepBackoff(ctx, &backoff) {
			return false
		}
	}
}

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
		if !sleepBackoff(ctx, &backoff) {
			return 0, false
		}
	}
}

func sleepBackoff(ctx context.Context, backoff *time.Duration) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(*backoff):
	}
	if *backoff < 2*time.Second {
		*backoff *= 2
	}
	return true
}

func (c *SlotConsumer) handle(ctx context.Context, m kafka.Message) bool {
	if !c.leaseStillValid(ctx) {
		if c.staleSkipped != nil {
			c.staleSkipped()
		}
		return false
	}
	var msg hqv1.WsPushMsg
	if err := proto.Unmarshal(m.Value, &msg); err != nil {
		// trace 贯穿：从 ws_push 消息头 traceparent 提取链路上下文关联上游日志。
		obs.LoggerWithTrace(kafkax.ContextWithTrace(ctx, m), c.log).
			Error("bad ws_push payload", "slot", c.slot, "err", err)
		return false
	}
	return c.dispatchMsg(ctx, m, &msg)
}

func (c *SlotConsumer) dispatchMsg(ctx context.Context, m kafka.Message, msg *hqv1.WsPushMsg) bool {
	if msg.GatewayId != c.selfID || msg.GatewaySlot != c.slot {
		if c.staleSkipped != nil {
			c.staleSkipped()
		}
		return false
	}
	switch p := msg.Payload.(type) {
	case *hqv1.WsPushMsg_Quotes:
		if p.Quotes == nil {
			return false
		}
		for _, t := range p.Quotes.Ticks {
			if t == nil {
				continue
			}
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
		if p.Kline == nil {
			return false
		}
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
		if p.Alert == nil {
			return false
		}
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

// ruleFromEventID 从 event_id（r{uuid-v7}-v{ver}-w{win}）提取规则 ID（见 docs/architecture/03-data-and-contracts.md）。
func ruleFromEventID(eventID string) string {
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
