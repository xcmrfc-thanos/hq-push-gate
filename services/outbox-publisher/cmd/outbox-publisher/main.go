// outbox-publisher 进程入口：轮询 outbox_event，发布 rule_bcast（U0 规则同步主通道，无 Debezium）。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/services/outbox-publisher/internal/config"
	"github.com/hqpush/gate/services/outbox-publisher/internal/repository"
)

const maxRetry = 8

// writeBackContext 构造状态回写 context：脱离父 ctx 取消（防止 SIGTERM 后刚发布完 Kafka
// 却因 ctx 已取消而无法回写，行卡在 PROCESSING 60s），同时保留 trace 等 context 值，并加 3s 上限。
func writeBackContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
}

type publishFailureKind int

const (
	publishFailureRetry publishFailureKind = iota
	publishFailureDead
	publishFailureBreakerOpen
)

// classifyPublishFailure 对发布失败分类：
//   - 熔断器开路（ErrOpen）属于依赖短暂不可用，释放回 PENDING 延迟重试且不消耗 retry_count；
//   - 其余真实发布失败才会计入重试，达到上限转死信。
func classifyPublishFailure(err error, retryCount int) publishFailureKind {
	if errors.Is(err, resilience.ErrOpen) {
		return publishFailureBreakerOpen
	}
	if retryCount+1 >= maxRetry {
		return publishFailureDead
	}
	return publishFailureRetry
}

// breakerOpenDelay 熔断器开路时延迟到冷却期结束再调度，避免在开路期间每个 poll tick 空转。
func breakerOpenDelay(b *resilience.Breaker, pollInterval time.Duration) time.Duration {
	delay := pollInterval
	if b != nil {
		if openTimeout := b.Config().OpenTimeout; openTimeout > delay {
			delay = openTimeout
		}
	}
	if delay <= 0 {
		delay = 5 * time.Second
	}
	return delay
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	configx.GuardProd([3]string{"OUTBOX_PUB_PG_DSN", cfg.PGDSN, config.DefaultPGDSN})
	shutdownTracing := obs.InitTracing(ctx, "outbox-publisher")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("outbox-publisher")
	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	pgBreaker := resilience.NewBreaker("outbox_postgres", resilience.DefaultConfig(), resMetrics)
	kafkaBreaker := resilience.NewBreaker("outbox_kafka", resilience.DefaultConfig(), resMetrics)

	store, err := repository.NewStore(cfg.PGDSN)
	if err != nil {
		log.Error("open postgres failed", "err", err)
		return
	}
	store.WithBreaker(pgBreaker)

	published := metrics.Counter("outbox_published_total", "成功发布的 outbox 事件数")
	failures := metrics.Counter("outbox_publish_failures_total", "发布失败次数")
	dead := metrics.Counter("outbox_dead_total", "超过重试上限的事件数")
	cleaned := metrics.Counter("outbox_cleanup_deleted_total", "清理的已发布 outbox 事件数")
	staleWrites := metrics.Counter("outbox_stale_write_total", "租约失效被乐观锁守卫丢弃的回写次数")

	// rule_bcast 为单分区广播语义，key 为空
	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(obs.TraceGinMiddleware())
	metrics.RegisterGin(r, func(ctx context.Context) bool { return store.Ping(ctx) == nil })
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: r, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("admin server failed", "err", err)
			stop()
		}
	}()

	logMarkResult := func(op, id string, ok bool, err error) {
		if err != nil {
			log.Error("outbox state write failed", "op", op, "id", id, "err", err)
		} else if !ok {
			staleWrites.WithLabelValues().Inc()
			log.Warn("outbox state write skipped: lease lost", "op", op, "id", id)
		}
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.PollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				rows, err := store.ClaimPending(ctx, cfg.BatchSize, maxRetry)
				if err != nil {
					log.Error("query outbox failed", "err", err)
					continue
				}
				for _, row := range rows {
					// 每个事件生成 trace_id，rule_bcast 头与失败日志关联（docs/08 §7.1.3）
					rowCtx, traceID := obs.EnsureTrace(ctx)
					traceLog := obs.LoggerWithTrace(rowCtx, log)

					// 先解析 JSON/枚举：解析失败属于不可恢复毒丸，直接死信，不能进入 Kafka 熔断器
					// （否则毒丸会被反复重试失败，熔断器打开后拖垮正常事件）。
					msg, perr := buildRuleMsg(row)
					if perr != nil {
						dead.WithLabelValues().Inc()
						traceLog.Error("poison outbox payload; mark dead",
							"trace_id", traceID, "id", row.ID, "err", perr)
						wbCtx, wbCancel := writeBackContext(rowCtx)
						ok, merr := store.MarkDead(wbCtx, row.ID, row.UpdatedAt, "decode payload: "+perr.Error())
						wbCancel()
						logMarkResult("dead", row.ID, ok, merr)
						continue
					}
					if err := kafkaBreaker.Do(rowCtx, func(cctx context.Context) error {
						return writer.PublishProto(cctx, contract.TopicRuleBcast, "", msg)
					}); err != nil {
						failures.WithLabelValues().Inc()
						switch classifyPublishFailure(err, row.RetryCount) {
						case publishFailureBreakerOpen:
							// 熔断器开路：释放回 PENDING 并延迟调度，不递增 retry_count，
							// 避免 Kafka 维护窗口把正常规则变更直接烧成 FAILED 死信。
							delay := breakerOpenDelay(kafkaBreaker, cfg.PollInterval)
							next := time.Now().Add(delay)
							traceLog.Warn("publish rule_bcast deferred: kafka breaker open",
								"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount,
								"delay", delay, "next_retry_at", next.Format(time.RFC3339), "err", err)
							wbCtx, wbCancel := writeBackContext(rowCtx)
							ok, merr := store.MarkDeferred(wbCtx, row.ID, row.UpdatedAt, err.Error(), next)
							wbCancel()
							logMarkResult("deferred", row.ID, ok, merr)
						case publishFailureDead:
							traceLog.Error("publish rule_bcast failed",
								"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount, "err", err)
							dead.WithLabelValues().Inc()
							wbCtx, wbCancel := writeBackContext(rowCtx)
							ok, merr := store.MarkDead(wbCtx, row.ID, row.UpdatedAt, err.Error())
							wbCancel()
							logMarkResult("dead", row.ID, ok, merr)
						default:
							traceLog.Error("publish rule_bcast failed",
								"trace_id", traceID, "id", row.ID, "retry_count", row.RetryCount, "err", err)
							backoff := time.Duration(1<<min(row.RetryCount, 5)) * 10 * time.Second // 10s/20s/40s/80s/160s/320s 封顶
							wbCtx, wbCancel := writeBackContext(rowCtx)
							ok, merr := store.MarkFailed(wbCtx, row.ID, row.UpdatedAt, err.Error(), time.Now().Add(backoff))
							wbCancel()
							logMarkResult("failed", row.ID, ok, merr)
						}
						continue
					}
					published.WithLabelValues().Inc()
					wbCtx, wbCancel := writeBackContext(rowCtx)
					ok, merr := store.MarkPublished(wbCtx, row.ID, row.UpdatedAt)
					wbCancel()
					logMarkResult("published", row.ID, ok, merr)
				}
			}
		}
	}()

	// 数据生命周期清理（docs/12 §1.1 #19）：仅删超过保留期的 PUBLISHED 事件，
	// PENDING/FAILED 保留供排查/重放；分批删除控制单事务锁窗口。
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(cfg.CleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				before := time.Now().Add(-cfg.Retention)
				var total int64
				for {
					n, err := store.CleanupBefore(ctx, before, cfg.CleanupBatch)
					if err != nil {
						log.Error("cleanup outbox failed", "err", err)
						break
					}
					total += n
					if n < int64(cfg.CleanupBatch) {
						break
					}
				}
				if total > 0 {
					cleaned.WithLabelValues().Add(float64(total))
					log.Info("outbox cleanup done", "deleted", total, "before", before.Format(time.RFC3339))
				}
			}
		}
	}()

	log.Info("outbox-publisher started", "poll", cfg.PollInterval, "http", cfg.HTTPAddr)
	<-ctx.Done()
	wg.Wait()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	cancel()
	if err := writer.Close(); err != nil {
		log.Warn("close kafka writer failed", "err", err)
	}
	if err := store.Close(); err != nil {
		log.Warn("close postgres failed", "err", err)
	}
	log.Info("outbox-publisher stopped")
}

// buildRuleMsg 将 outbox payload（biz-service 写入的 RuleMsg 对齐 JSON）解析为 protobuf 消息。
// 契约 K2 兜底：历史 DELETE 载荷缺失 market/ruleType 时仍允许仅透传 ruleId+version+op。
// 重复发布无害：Flink 按 (rule_id, version) 幂等覆盖。
func buildRuleMsg(r *repository.OutboxRow) (*hqv1.RuleMsg, error) {
	var p struct {
		RuleID      string `json:"ruleId"`
		Version     int64  `json:"version"`
		Op          string `json:"op"`
		Market      string `json:"market"`
		Symbol      string `json:"symbol"`
		RuleType    string `json:"ruleType"`
		Condition   string `json:"condition"`
		CooldownSec int32  `json:"cooldownSec"`
	}
	if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
		return nil, err
	}
	if p.RuleID == "" {
		return nil, errors.New("missing ruleId")
	}
	op := p.Op
	if op == "" {
		op = "UPSERT"
	}
	if op != "UPSERT" && op != "DELETE" {
		return nil, errors.New("unknown op: " + op)
	}
	if op == "DELETE" && (p.Market == "" || p.RuleType == "") {
		// K2 兼容兜底：历史已入库 DELETE 未写全字段时仅透传 ruleId/version/op。
		// 但若 market 或 symbol 为空，绝不能用空 symbol 构造 "A_SHARE:" 僵尸键发往 Flink，
		// 必须显式报错（由调用方记日志并转死信），避免下游残留无法撤销的幽灵规则。
		if p.Market == "" || p.Symbol == "" {
			return nil, fmt.Errorf("k2 degraded DELETE missing market or symbol: market=%q symbol=%q", p.Market, p.Symbol)
		}
		market, ok := hqv1.Market_value[p.Market]
		if !ok {
			return nil, errors.New("unknown market: " + p.Market)
		}
		return &hqv1.RuleMsg{
			RuleId:  p.RuleID,
			Version: p.Version,
			Op:      "DELETE",
			Market:  hqv1.Market(market),
			Symbol:  p.Symbol,
		}, nil
	}
	market, ok := hqv1.Market_value[p.Market]
	if !ok {
		return nil, errors.New("unknown market: " + p.Market)
	}
	ruleType, ok := hqv1.RuleType_value[p.RuleType]
	if !ok {
		return nil, errors.New("unknown rule type: " + p.RuleType)
	}
	return &hqv1.RuleMsg{
		RuleId:      p.RuleID,
		Version:     p.Version,
		Op:          op,
		Market:      hqv1.Market(market),
		Symbol:      p.Symbol,
		Type:        hqv1.RuleType(ruleType),
		Condition:   p.Condition,
		CooldownSec: p.CooldownSec,
	}, nil
}
