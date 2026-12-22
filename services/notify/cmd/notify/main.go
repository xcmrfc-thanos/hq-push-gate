// notify 进程入口：消费 alert_event（内嵌 alert-inbox），投递 ws_push，重试与死信，超窗过期。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/configx"
	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/featureflags"
	"github.com/hqpush/gate/packages/kafkax"
	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/packages/resilience"
	"github.com/hqpush/gate/packages/secretx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/channel"
	"github.com/hqpush/gate/services/notify/internal/config"
	"github.com/hqpush/gate/services/notify/internal/repository"
	"github.com/hqpush/gate/services/notify/internal/transport"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	configx.GuardProd(
		[3]string{"NOTIFY_INTERNAL_TOKEN", cfg.InternalToken, "dev-internal-token"},
		[3]string{"NOTIFY_HOOK_SECRET", cfg.HookSecret, ""}, // 回调验签密钥：prod 必须非空（docs/10 §9）
	)
	shutdownTracing := obs.InitTracing(ctx, "notify")
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = shutdownTracing(sctx)
	}()
	log := obs.NewLogger("notify")
	metrics := obs.NewMetrics()
	resMetrics := resilience.NewMetrics(metrics.Registry)
	pgBreaker := resilience.NewBreaker("notify_postgres", resilience.DefaultConfig(), resMetrics)
	redisBreaker := resilience.NewBreaker("notify_redis", resilience.DefaultConfig(), resMetrics)
	kafkaBreaker := resilience.NewBreaker("notify_kafka", resilience.DefaultConfig(), resMetrics)

	pgStore, err := repository.NewPGStore(cfg.PGDSN)
	if err != nil {
		log.Error("open postgres failed", "err", err)
		return
	}
	defer pgStore.Close()
	pgStore.WithBreaker(pgBreaker)

	rdb := redis.NewClient(&redis.Options{Addr: cfg.RedisAddr, Password: cfg.RedisPass})
	defer rdb.Close()

	writer := kafkax.NewWriter(cfg.KafkaBrokers, log)
	defer writer.Close()

	inbox := application.NewInboxService(
		repository.NewAlertStore(pgStore),
		repository.NewRedisRoute(rdb).WithBreaker(redisBreaker),
		repository.NewKafkaPublisherWithBreaker(writer, kafkaBreaker),
		log, metrics, contract.AlertWindowSec*time.Second,
	)
	pull := application.NewPullService(pgStore, contract.AlertWindowSec*time.Second)

	// 渠道通知（docs/10 §4；B16-B 渠道配置化）：DB 密文配置 30s 热加载，env 兜底；
	// 未配置的通道自动降级。主密钥未配 → 全 env 兜底（兼容现网）。
	ring, err := secretx.LoadKeys()
	if err != nil {
		// 无主密钥时历史明文 user_vip webhook 仍兼容；v1: 密文绑定将在 VipByID 返回明确错误（fail-closed）。
		log.Warn("master keys not configured; channel configs fall back to env, encrypted user_vip IM webhooks unavailable", "err", err)
	} else {
		pgStore.SetRing(ring) // api_developer_config app_secret / user_vip webhook v1: 密文解密
	}
	prov := channel.NewConfigProvider(pgStore.DB(), ring, 30*time.Second)
	mailSender := channel.NewDynamicMailSender(prov, channel.MailConfig{
		Host: cfg.Mail.Host, Port: cfg.Mail.Port, TLSMode: cfg.Mail.TLSMode,
		Username: cfg.Mail.Username, Password: cfg.Mail.Password, Sender: cfg.Mail.Sender,
	})
	smsSender := channel.NewDynamicSmsSender(prov, channel.SmsConfig{
		Provider: cfg.Sms.Provider, AccessKeyID: cfg.Sms.AccessKeyID,
		AccessKeySecret: cfg.Sms.AccessKeySecret, SignName: cfg.Sms.SignName,
		TemplateCode: cfg.Sms.TemplateCode, Endpoint: cfg.Sms.Endpoint,
	})
	breaker := channel.NewCircuitBreaker(rdb, channel.Limits{
		MailDaily:     cfg.MailDailyLimit,
		SmsDaily:      cfg.SmsDailyLimit,
		SmsUserDaily:  cfg.SmsUserDailyLimit,
		MailUserDaily: cfg.MailUserDailyLimit,
	})
	// 灰度开关（docs/13 §三）：默认全量保持现网行为，可用 FF_NOTIFY_IM_DISPATCH/FF_NOTIFY_WEBHOOK_DISPATCH 按用户百分比灰度。
	ff := featureflags.New("FF", map[string]int{
		"notify_im_dispatch":      100,
		"notify_webhook_dispatch": 100,
	})
	for _, flagErr := range ff.Errors() {
		log.Warn("feature flag config ignored", "err", flagErr)
	}
	dispatcher := application.NewDispatcher(pgStore, mailSender, smsSender,
		channel.NewIMSender("dd"), channel.NewIMSender("feishu"), breaker,
		application.DispatchConfig{MajorPct: cfg.MajorPct}, log, metrics).
		WithFeatureFlags(ff)
	// 投递 worker 使用独立上下文：收到停机信号后先等待 Kafka 消费者停止，
	// 再取消投递上下文，让 dispatcher 用有界宽限上下文排空队列残留任务。
	dispatchCtx, cancelDispatch := context.WithCancel(context.Background())
	defer cancelDispatch()
	dispatcher.Start(dispatchCtx, cfg.DispatchWorkers, cfg.DispatchQueueSize)
	inbox.SetDeliverHookWithEndpoints(func(ctx context.Context, d *hqv1.AlertDelivery, ruleID, prefer, endpointIDsJSON string) {
		dispatcher.DispatchAsyncWithEndpoints(ctx, d, ruleID, prefer, endpointIDsJSON)
	})

	alertsHandled := metrics.Counter("notify_alert_events_total", "处理的 alert_event 数")
	retriesTotal := metrics.Counter("notify_retries_total", "notify_retry 重投次数")
	deadTotal := metrics.Counter("notify_dead_letters_total", "进入死信的消息数")
	cleanedTotal := metrics.Counter("notify_send_log_cleanup_total", "清理的 notify_send_log 条数")
	alertCleanedTotal := metrics.Counter("notify_alert_record_cleanup_total", "清理的 alert_record 终态条数")

	var consumers sync.WaitGroup
	consumers.Add(2)

	// alert_event 主消费循环
	go func() {
		defer consumers.Done()
		reader := kafkax.NewReader(kafkax.ReaderConfig{
			Brokers: cfg.KafkaBrokers, Group: cfg.GroupID, Topic: contract.TopicAlertEvent,
		})
		defer reader.Close()
		var fetchBackoff time.Duration
		for {
			m, err := reader.FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Error("fetch alert_event failed", "err", err)
				fetchBackoff = nextConsumeBackoff(fetchBackoff)
				if !sleepWithContext(ctx, fetchBackoff) {
					return
				}
				continue
			}
			fetchBackoff = 0
			var evt hqv1.AlertEvent
			if err := proto.Unmarshal(m.Value, &evt); err != nil {
				log.Error("bad alert_event payload", "err", err)
				reason := errors.New("bad alert_event payload: " + err.Error())
				if dlqErr := deadLetterWithBackoff(ctx, log, writer, contract.TopicAlertEvent, m.Key, m.Value, reason); dlqErr != nil {
					return // ctx 取消退出（未提交 offset，消息可由同组重放）
				}
				_ = reader.CommitMessages(context.Background(), m)
				continue
			}
			msgCtx := kafkax.ContextWithTrace(ctx, m) // trace 贯穿：alert_event -> inbox -> ws_push
			if err := inbox.HandleAlertEvent(msgCtx, &evt); err != nil {
				// 写库/路由失败：转 notify_retry；写 Kafka 失败时原地退避重试，
				// 不能只 continue（kafka-go FetchMessage 已推进内部 offset，不 commit 不会自动重放）。
				obs.LoggerWithTrace(msgCtx, log).Error("handle alert event failed", "event_id", evt.EventId, "err", err)
				if retryErr := publishRetryWithBackoff(msgCtx, log, writer, contract.TopicAlertEvent, &m, &evt, retriesTotal); retryErr != nil {
					return // ctx 取消退出
				}
				_ = reader.CommitMessages(context.Background(), m)
				continue
			}
			alertsHandled.WithLabelValues().Inc()
			_ = reader.CommitMessages(context.Background(), m)
		}
	}()

	// notify_retry 重试消费循环：超过 MAX_RETRY 进死信
	go func() {
		defer consumers.Done()
		reader := kafkax.NewReader(kafkax.ReaderConfig{
			Brokers: cfg.KafkaBrokers, Group: cfg.RetryGroupID, Topic: contract.TopicNotifyRetry,
		})
		defer reader.Close()
		var fetchBackoff time.Duration
		for {
			m, err := reader.FetchMessage(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				log.Error("fetch notify_retry failed", "err", err)
				fetchBackoff = nextConsumeBackoff(fetchBackoff)
				if !sleepWithContext(ctx, fetchBackoff) {
					return
				}
				continue
			}
			fetchBackoff = 0
			var evt hqv1.AlertEvent
			if err := proto.Unmarshal(m.Value, &evt); err != nil {
				reason := errors.New("bad notify_retry payload: " + err.Error())
				if dlqErr := deadLetterWithBackoff(ctx, log, writer, contract.TopicNotifyRetry, m.Key, m.Value, reason); dlqErr != nil {
					return
				}
				_ = reader.CommitMessages(context.Background(), m)
				continue
			}
			msgCtx := kafkax.ContextWithTrace(ctx, m)
			if err := waitRetryAt(msgCtx, &m); err != nil {
				return
			}
			if err := inbox.HandleAlertEvent(msgCtx, &evt); err != nil {
				count := retryCount(&m) + 1
				if count > cfg.MaxRetry {
					deadTotal.WithLabelValues().Inc()
					reason := errors.New("max retry exceeded: " + err.Error())
					if dlqErr := deadLetterWithBackoff(msgCtx, log, writer, contract.TopicNotifyRetry, m.Key, m.Value, reason); dlqErr != nil {
						return
					}
					_ = reader.CommitMessages(context.Background(), m)
					continue
				}
				obs.LoggerWithTrace(msgCtx, log).Warn("retry alert event", "event_id", evt.EventId, "count", count, "err", err)
				if retryErr := publishRetryWithBackoff(msgCtx, log, writer, contract.TopicNotifyRetry, &m, &evt, retriesTotal); retryErr != nil {
					return // ctx 取消退出
				}
				_ = reader.CommitMessages(context.Background(), m)
				continue
			}
			_ = reader.CommitMessages(context.Background(), m)
		}
	}()

	// 超窗 EXPIRED 扫描（保留窗口 72h，docs/07 §6）
	go func() {
		ticker := time.NewTicker(cfg.ExpireInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n, err := pgStore.ExpireStale(ctx, time.Now(), contract.AlertWindowSec*time.Second)
				if err != nil {
					log.Error("expire stale failed", "err", err)
					continue
				}
				if n > 0 {
					log.Info("expired stale deliveries", "count", n)
				}
			}
		}
	}()

	// 数据生命周期清理（docs/12 §1.1 #19）：notify_send_log 分批删除超过保留期的记录。
	go func() {
		ticker := time.NewTicker(cfg.CleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				before := time.Now().Add(-cfg.SendLogRetention)
				var total int64
				for {
					n, err := pgStore.CleanupSendLogsBefore(ctx, before, cfg.CleanupBatchLimit)
					if err != nil {
						log.Error("cleanup send_log failed", "err", err)
						break
					}
					total += n
					if n < int64(cfg.CleanupBatchLimit) {
						break
					}
				}
				if total > 0 {
					cleanedTotal.WithLabelValues().Add(float64(total))
					log.Info("send_log cleanup done", "deleted", total, "before", before.Format(time.RFC3339))
				}
				alertBefore := time.Now().Add(-cfg.AlertRecordRetention)
				var alertTotal int64
				for {
					n, err := pgStore.CleanupAlertRecordsBefore(ctx, alertBefore, cfg.CleanupBatchLimit)
					if err != nil {
						log.Error("cleanup alert_record failed", "err", err)
						break
					}
					alertTotal += n
					if n < int64(cfg.CleanupBatchLimit) {
						break
					}
				}
				if alertTotal > 0 {
					alertCleanedTotal.WithLabelValues().Add(float64(alertTotal))
					log.Info("alert_record cleanup done", "deleted", alertTotal, "before", alertBefore.Format(time.RFC3339))
				}
			}
		}
	}()

	// 内部 API：补拉/ACK + 服务商回调 + 渠道配置管理 + 投递统计（B28）+ 健康检查 + 指标
	mux := transport.NewInternalMux(pull, pgStore, cfg.InternalToken)
	transport.RegisterHookTest(mux, pgStore, cfg.InternalToken)
	transport.RegisterRadarHook(mux, pgStore, mailSender, cfg.InternalToken, transport.RadarHookDeps{Breaker: breaker, Log: log})
	transport.RegisterHooks(mux, pgStore, repository.NewRuleBcastPublisher(writer).WithBreaker(kafkaBreaker), cfg.InternalToken, cfg.HookSecret, log,
		transport.WithHookRedis(rdb))
	transport.RegisterChannelAdmin(mux, transport.ChannelAdminDeps{
		DB: pgStore.DB(), Ring: ring, Prov: prov, Token: cfg.InternalToken,
	})
	transport.RegisterUserData(mux, pgStore, cfg.InternalToken)
	metrics.RegisterGin(mux, func(ctx context.Context) bool { return pgStore.Ping(ctx) == nil })
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second} // trace/recovery 中间件已在 Gin 链内
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("internal api failed", "err", err)
			stop()
		}
	}()
	log.Info("notify started", "addr", cfg.HTTPAddr)

	<-ctx.Done()
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	_ = srv.Shutdown(shutdownCtx)
	cancelShutdown()
	consumers.Wait()
	cancelDispatch()
	dispatcher.Wait()
	log.Info("notify stopped")
}

// rawPublisher Kafka 原始消息发布接口（*kafkax.Writer 实现；单测可替换）。
type rawPublisher interface {
	PublishRaw(ctx context.Context, topic, key string, value []byte, headers ...kafka.Header) error
}

// deadLetterPublisher 可靠死信写入接口（*kafkax.Writer 实现）。
type deadLetterPublisher interface {
	DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error
}

const (
	consumeBackoffInitial = 200 * time.Millisecond
	consumeBackoffMax     = 5 * time.Second
	deadLetterBackoffInit = 200 * time.Millisecond
	deadLetterBackoffMax  = 5 * time.Second
)

// sleepWithContext 等待 d 或 ctx 取消；返回 false 表示 ctx 已取消。
func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// nextConsumeBackoff Kafka FetchMessage 非取消错误的指数退避（200ms→5s）。
func nextConsumeBackoff(current time.Duration) time.Duration {
	if current < consumeBackoffInitial {
		return consumeBackoffInitial
	}
	next := current * 2
	if next > consumeBackoffMax {
		return consumeBackoffMax
	}
	return next
}

// deadLetterWithBackoff 死信写入失败时原地指数退避重试，直到成功或 ctx 取消；
// 返回非 nil 时调用方不得提交源 offset。
func deadLetterWithBackoff(ctx context.Context, log *slog.Logger, w deadLetterPublisher,
	source string, key, payload []byte, reason error) error {
	return deadLetterWithBackoffTiming(ctx, log, w, source, key, payload, reason,
		deadLetterBackoffInit, deadLetterBackoffMax)
}

func deadLetterWithBackoffTiming(ctx context.Context, log *slog.Logger, w deadLetterPublisher,
	source string, key, payload []byte, reason error, initial, max time.Duration) error {
	if initial <= 0 {
		initial = deadLetterBackoffInit
	}
	if max < initial {
		max = initial
	}
	if reason == nil {
		reason = errors.New("unknown")
	}
	backoff := initial
	for {
		err := w.DeadLetterWithErr(ctx, source, key, payload, reason.Error())
		if err == nil {
			return nil
		}
		obs.LoggerWithTrace(ctx, log).Error("publish dead letter failed, retrying in place",
			"source", source, "key", string(key), "err", err, "backoff", backoff)
		if !sleepWithContext(ctx, backoff) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		backoff *= 2
		if backoff > max {
			backoff = max
		}
	}
}

// publishRetryWithBackoff 转投重试 Topic；失败时原地退避重试直到成功或 ctx 取消。
// 关键：不能只 continue 不 commit——kafka-go FetchMessage 已推进内部 offset，
// 下一条 FetchMessage 会跳过失败消息；必须显式重试/暂停分区。
func publishRetryWithBackoff(ctx context.Context, log *slog.Logger, w rawPublisher, source string,
	m *kafka.Message, evt *hqv1.AlertEvent, counter *prometheus.CounterVec) error {
	backoff := time.Second
	for {
		if err := publishRetry(ctx, w, source, m, evt, counter); err == nil {
			return nil
		} else {
			obs.LoggerWithTrace(ctx, log).Error("publishRetry failed, retrying in place",
				"event_id", evt.EventId, "err", err, "backoff", backoff)
		}
		if !sleepWithContext(ctx, backoff) {
			return ctx.Err()
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// publishRetry 转投重试 Topic，携带重试计数与下次可重试时间 header；返回 error，调用方按结果决定是否提交 offset。
// 必须过滤旧 x-retry-count / x-retry-at 后追加新值，否则消费端读取旧 header 会退化为永久 0 退避死循环。
func publishRetry(ctx context.Context, w rawPublisher, source string, m *kafka.Message, evt *hqv1.AlertEvent, counter *prometheus.CounterVec) error {
	nextCount := retryCount(m) + 1
	delay := retryBackoff(nextCount)
	hdrs := make([]kafka.Header, 0, len(m.Headers)+2)
	for _, h := range m.Headers {
		if strings.EqualFold(h.Key, "x-retry-count") || strings.EqualFold(h.Key, "x-retry-at") {
			continue
		}
		hdrs = append(hdrs, h)
	}
	hdrs = append(hdrs, kafka.Header{Key: "x-retry-count", Value: []byte(strconv.Itoa(nextCount))})
	hdrs = append(hdrs, kafka.Header{Key: "x-retry-at", Value: []byte(time.Now().Add(delay).UTC().Format(time.RFC3339))})
	val, err := proto.Marshal(evt)
	if err != nil {
		return err
	}
	if pubErr := w.PublishRaw(ctx, contract.TopicNotifyRetry, string(m.Key), val, hdrs...); pubErr != nil {
		return pubErr
	}
	counter.WithLabelValues().Inc()
	return nil
}

// retryBackoff 重试退避：2s 起步，指数增长，封顶 30s。
func retryBackoff(count int) time.Duration {
	if count < 1 {
		count = 1
	}
	d := time.Duration(1<<min(count-1, 4)) * 2 * time.Second
	if d > 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// waitRetryAt 读取最后一条 x-retry-at，未到期则等待（单分区内退避，避免故障时紧密自旋）。
func waitRetryAt(ctx context.Context, m *kafka.Message) error {
	for i := len(m.Headers) - 1; i >= 0; i-- {
		h := m.Headers[i]
		if !strings.EqualFold(h.Key, "x-retry-at") {
			continue
		}
		t, err := time.Parse(time.RFC3339, string(h.Value))
		if err != nil {
			return nil
		}
		wait := time.Until(t)
		if wait <= 0 {
			return nil
		}
		if wait > 30*time.Second {
			wait = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		return nil
	}
	return nil
}

// retryCount 从消息头读取最后一条 x-retry-count（双保险：publishRetry 已过滤旧头）。
func retryCount(m *kafka.Message) int {
	for i := len(m.Headers) - 1; i >= 0; i-- {
		h := m.Headers[i]
		if strings.EqualFold(h.Key, "x-retry-count") {
			n, _ := strconv.Atoi(string(h.Value))
			return n
		}
	}
	return 0
}
