package engine

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/market-worker/internal/domain"
)

// ProtoBatchPublisher 定义引擎输出 Kafka 批量发布端口（*kafkax.Writer 天然实现）。
type ProtoBatchPublisher interface {
	PublishProtoBatch(ctx context.Context, topic string, records []kafkax.ProtoRecord) error
}

// MessageConsumer 定义引擎 Kafka 消费端口（*kafka.Reader 天然实现，便于单测注入）。
type MessageConsumer interface {
	FetchMessage(ctx context.Context) (kafka.Message, error)
	CommitMessages(ctx context.Context, msgs ...kafka.Message) error
	Close() error
}

// Metrics 聚合 Go 轻量实时计算引擎 Prometheus 指标。
type Metrics struct {
	ActiveRules  *prometheus.GaugeVec
	RuleHits     *prometheus.CounterVec
	KlineEmitted *prometheus.CounterVec
	LateDropped  *prometheus.CounterVec
}

// NewMetrics 在服务级注册表上注册全部 market_engine_* 指标。
func NewMetrics(m *obs.Metrics) *Metrics {
	return &Metrics{
		ActiveRules:  m.Gauge("market_engine_active_rules", "Go 轻量引擎当前活跃规则数"),
		RuleHits:     m.Counter("market_engine_rule_hits_total", "Go 轻量引擎累计规则命中告警数"),
		KlineEmitted: m.Counter("market_engine_kline_emitted_total", "Go 轻量引擎累计输出 1m K 线数"),
		LateDropped:  m.Counter("market_engine_late_dropped_total", "Go 轻量引擎丢弃的迟到 K 线 Tick 数"),
	}
}

// RunnerConfig 定义 Go 轻量计算引擎运行器装配参数。
type RunnerConfig struct {
	Brokers        []string
	GroupID        string
	PGDSN          string
	KlineGraceMS   int64
	FlushTickEvery time.Duration // 定时刷写空闲 1m K 线与清理过期规则的周期（默认 500ms）
	Writer         ProtoBatchPublisher
	OnceStore      OnceStore
	Metrics        *Metrics
	Log            *slog.Logger

	// 可选测试注入消费者（生产为空时自动创建 Kafka Reader）。
	TickConsumer MessageConsumer
	RuleConsumer MessageConsumer
}

// Runner 编排 Go 轻量实时计算引擎的 PG 水合、rule_bcast/tick_raw 双消费、周期刷写与批量输出。
type Runner struct {
	cfg    RunnerConfig
	rules  *RuleEngine
	klines *KlineEngine
}

// NewRunner 创建 Go 轻量计算引擎运行器。
func NewRunner(cfg RunnerConfig) *Runner {
	if cfg.GroupID == "" {
		cfg.GroupID = "market-worker-engine"
	}
	if cfg.KlineGraceMS < 0 {
		cfg.KlineGraceMS = 0
	}
	if cfg.FlushTickEvery <= 0 {
		cfg.FlushTickEvery = 500 * time.Millisecond
	}
	return &Runner{
		cfg:    cfg,
		rules:  NewRuleEngine(cfg.OnceStore, cfg.Metrics, cfg.Log),
		klines: NewKlineEngine(cfg.KlineGraceMS, true, cfg.Metrics, cfg.Log),
	}
}

// Rules 返回底层规则引擎实例（供诊断或测试检查状态）。
func (r *Runner) Rules() *RuleEngine { return r.rules }

// Klines 返回底层 1m K 线聚合引擎实例（供诊断或测试检查状态）。
func (r *Runner) Klines() *KlineEngine { return r.klines }

// Run 执行启动 PG 规则水合、并发消费 rule_bcast 与 tick_raw、周期刷写空闲 K 线与清理过期规则；
// ctx 取消后等待所有子协程退出并执行有界最终 K 线冲刷。
func (r *Runner) Run(ctx context.Context) {
	if _, err := r.rules.HydrateFromPG(ctx, r.cfg.PGDSN); err != nil && r.cfg.Log != nil {
		r.cfg.Log.Error("hydrate rules from postgres failed; continuing with live rule_bcast", "err", err)
	}

	ruleConsumer, ruleReader := r.openConsumer(r.cfg.RuleConsumer, r.cfg.GroupID+"-rules", contract.TopicRuleBcast, false)
	defer func() { _ = ruleConsumer.Close() }()

	tickConsumer, tickReader := r.openConsumer(r.cfg.TickConsumer, r.cfg.GroupID+"-ticks", contract.TopicTickRaw, true)
	defer func() { _ = tickConsumer.Close() }()

	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		kafkax.NewConsumerBuilder(ruleReader, r.cfg.Log).
			WithMessageReader(ruleConsumer).
			WithAutoCommit().
			Run(ctx, r.handleRuleMessage)
	}()
	go func() {
		defer wg.Done()
		kafkax.NewConsumerBuilder(tickReader, r.cfg.Log).
			WithMessageReader(tickConsumer).
			WithAutoCommit().
			Run(ctx, r.handleTickMessage)
	}()
	go func() {
		defer wg.Done()
		r.runMaintenanceLoop(ctx)
	}()

	wg.Wait()

	finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if remaining := r.klines.FlushAll(); len(remaining) > 0 {
		r.publishKlines(finalCtx, remaining)
	}
}

func (r *Runner) openConsumer(
	injected MessageConsumer, group, topic string, startFromLatest bool,
) (MessageConsumer, *kafka.Reader) {
	if injected != nil {
		return injected, nil
	}
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers:         r.cfg.Brokers,
		Group:           group,
		Topic:           topic,
		StartFromLatest: startFromLatest,
	})
	return reader, reader
}

func (r *Runner) runMaintenanceLoop(ctx context.Context) {
	ticker := time.NewTicker(r.cfg.FlushTickEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			nowMs := now.UnixMilli()
			if due := r.klines.FlushDue(nowMs); len(due) > 0 {
				r.publishKlines(ctx, due)
			}
			r.rules.CleanupExpired(nowMs)
		}
	}
}

func (r *Runner) handleRuleMessage(msgCtx context.Context, m kafka.Message) error {
	var rule hqv1.RuleMsg
	if err := proto.Unmarshal(m.Value, &rule); err != nil {
		if r.cfg.Log != nil {
			obs.LoggerWithTrace(msgCtx, r.cfg.Log).Error("bad rule_bcast payload", "err", err)
		}
		return nil
	}
	r.rules.ApplyRule(&rule)
	return nil
}

func (r *Runner) handleTickMessage(msgCtx context.Context, m kafka.Message) error {
	var tick hqv1.Tick
	if err := proto.Unmarshal(m.Value, &tick); err != nil {
		if r.cfg.Log != nil {
			obs.LoggerWithTrace(msgCtx, r.cfg.Log).Error("bad tick_raw payload for engine", "err", err)
		}
		return nil
	}
	if tick.TraceId == "" {
		tick.TraceId = obs.TraceFromCtx(msgCtx)
	} else if obs.TraceFromCtx(msgCtx) == "" {
		msgCtx = obs.WithTrace(msgCtx, tick.TraceId)
	}

	if alerts := r.rules.ProcessTick(msgCtx, &tick); len(alerts) > 0 {
		r.publishAlerts(msgCtx, alerts)
	}
	if klines := r.klines.ProcessTick(&tick); len(klines) > 0 {
		r.publishKlines(msgCtx, klines)
	}
	return nil
}

func (r *Runner) publishAlerts(ctx context.Context, alerts []*hqv1.AlertEvent) {
	if r.cfg.Writer == nil || len(alerts) == 0 {
		return
	}
	records := make([]kafkax.ProtoRecord, len(alerts))
	for i, evt := range alerts {
		records[i] = kafkax.ProtoRecord{Key: evt.RuleId, Msg: evt}
	}
	if err := r.cfg.Writer.PublishProtoBatch(ctx, contract.TopicAlertEvent, records); err != nil && r.cfg.Log != nil {
		obs.LoggerWithTrace(ctx, r.cfg.Log).Error("publish alert_event batch failed",
			"count", len(records), "err", err)
	}
}

func (r *Runner) publishKlines(ctx context.Context, klines []*hqv1.Kline) {
	if r.cfg.Writer == nil || len(klines) == 0 {
		return
	}
	records := make([]kafkax.ProtoRecord, len(klines))
	for i, k := range klines {
		records[i] = kafkax.ProtoRecord{Key: domain.SymbolKey(k.Market, k.Symbol), Msg: k}
	}
	if err := r.cfg.Writer.PublishProtoBatch(ctx, contract.TopicSnapshotKline, records); err != nil && r.cfg.Log != nil {
		obs.LoggerWithTrace(ctx, r.cfg.Log).Error("publish snapshot_kline batch failed",
			"count", len(records), "err", err)
	}
}
