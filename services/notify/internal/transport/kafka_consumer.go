package transport

import (
	"context"
	"errors"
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
)

const kafkaCommitTimeout = 5 * time.Second

// AlertEventHandler 告警事件处理用例接口（由 application.InboxService 实现）。
type AlertEventHandler interface {
	HandleAlertEvent(ctx context.Context, evt *hqv1.AlertEvent) error
}

// RawPublisher Kafka 原始消息发布接口（由 *kafkax.Writer 实现）。
type RawPublisher interface {
	PublishRaw(ctx context.Context, topic, key string, value []byte, headers ...kafka.Header) error
}

// DeadLetterPublisher 死信消息可靠写入接口（由 *kafkax.Writer 实现）。
type DeadLetterPublisher interface {
	DeadLetterWithErr(ctx context.Context, srcTopic string, key, payload []byte, reason string) error
}

// AlertConsumerConfig Kafka 主消费与重试消费配置。
type AlertConsumerConfig struct {
	Brokers      []string
	GroupID      string
	RetryGroupID string
	MaxRetry     int
}

// AlertConsumer 管理 alert_event 主消费循环与 notify_retry 重试消费循环。
type AlertConsumer struct {
	cfg           AlertConsumerConfig
	handler       AlertEventHandler
	writer        *kafkax.Writer
	log           *slog.Logger
	alertsHandled *prometheus.CounterVec
	retriesTotal  *prometheus.CounterVec
	deadTotal     *prometheus.CounterVec
	wg            sync.WaitGroup
}

// NewAlertConsumer 构造 Kafka 告警消费者运行器。
func NewAlertConsumer(cfg AlertConsumerConfig, handler AlertEventHandler, writer *kafkax.Writer,
	log *slog.Logger, m *obs.Metrics) *AlertConsumer {
	if log == nil {
		log = slog.Default()
	}
	return &AlertConsumer{
		cfg:           cfg,
		handler:       handler,
		writer:        writer,
		log:           log,
		alertsHandled: m.Counter("notify_alert_events_total", "处理的 alert_event 数"),
		retriesTotal:  m.Counter("notify_retries_total", "notify_retry 重投次数"),
		deadTotal:     m.Counter("notify_dead_letters_total", "进入死信的消息数"),
	}
}

// Start 启动主消费与重试消费两个后台协程。
func (c *AlertConsumer) Start(ctx context.Context) {
	c.wg.Add(2)
	go c.runPrimaryLoop(ctx)
	go c.runRetryLoop(ctx)
}

// Wait 阻塞直到全部消费协程优雅退出。
func (c *AlertConsumer) Wait() {
	c.wg.Wait()
}

func (c *AlertConsumer) runPrimaryLoop(ctx context.Context) {
	defer c.wg.Done()
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: c.cfg.Brokers, Group: c.cfg.GroupID, Topic: contract.TopicAlertEvent,
	})
	defer reader.Close()
	var fetchBackoff time.Duration
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Error("fetch alert_event failed", "err", err)
			fetchBackoff = nextConsumeBackoff(fetchBackoff)
			if !sleepWithContext(ctx, fetchBackoff) {
				return
			}
			continue
		}
		fetchBackoff = 0
		var evt hqv1.AlertEvent
		if err := proto.Unmarshal(m.Value, &evt); err != nil {
			c.log.Error("bad alert_event payload", "err", err)
			reason := errors.New("bad alert_event payload: " + err.Error())
			if dlqErr := deadLetterWithBackoff(ctx, c.log, c.writer, contract.TopicAlertEvent, m.Key, m.Value, reason); dlqErr != nil {
				return
			}
			commitMessage(reader, m, c.log)
			continue
		}
		msgCtx := kafkax.ContextWithTrace(ctx, m)
		if err := c.handler.HandleAlertEvent(msgCtx, &evt); err != nil {
			obs.LoggerWithTrace(msgCtx, c.log).Error("handle alert event failed", "event_id", evt.EventId, "err", err)
			if retryErr := publishRetryWithBackoff(msgCtx, c.log, c.writer, contract.TopicAlertEvent, &m, &evt, c.retriesTotal); retryErr != nil {
				return
			}
			commitMessage(reader, m, c.log)
			continue
		}
		c.alertsHandled.WithLabelValues().Inc()
		commitMessage(reader, m, c.log)
	}
}

func (c *AlertConsumer) runRetryLoop(ctx context.Context) {
	defer c.wg.Done()
	reader := kafkax.NewReader(kafkax.ReaderConfig{
		Brokers: c.cfg.Brokers, Group: c.cfg.RetryGroupID, Topic: contract.TopicNotifyRetry,
	})
	defer reader.Close()
	var fetchBackoff time.Duration
	for {
		m, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.log.Error("fetch notify_retry failed", "err", err)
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
			if dlqErr := deadLetterWithBackoff(ctx, c.log, c.writer, contract.TopicNotifyRetry, m.Key, m.Value, reason); dlqErr != nil {
				return
			}
			commitMessage(reader, m, c.log)
			continue
		}
		msgCtx := kafkax.ContextWithTrace(ctx, m)
		if err := waitRetryAt(msgCtx, &m); err != nil {
			return
		}
		if err := c.handler.HandleAlertEvent(msgCtx, &evt); err != nil {
			count := retryCount(&m) + 1
			if count > c.cfg.MaxRetry {
				c.deadTotal.WithLabelValues().Inc()
				reason := errors.New("max retry exceeded: " + err.Error())
				if dlqErr := deadLetterWithBackoff(ctx, c.log, c.writer, contract.TopicNotifyRetry, m.Key, m.Value, reason); dlqErr != nil {
					return
				}
				commitMessage(reader, m, c.log)
				continue
			}
			obs.LoggerWithTrace(msgCtx, c.log).Warn("retry alert event", "event_id", evt.EventId, "count", count, "err", err)
			if retryErr := publishRetryWithBackoff(msgCtx, c.log, c.writer, contract.TopicNotifyRetry, &m, &evt, c.retriesTotal); retryErr != nil {
				return
			}
			commitMessage(reader, m, c.log)
			continue
		}
		commitMessage(reader, m, c.log)
	}
}

func commitMessage(reader *kafka.Reader, msg kafka.Message, log *slog.Logger) {
	commitCtx, cancel := context.WithTimeout(context.Background(), kafkaCommitTimeout)
	defer cancel()
	if err := reader.CommitMessages(commitCtx, msg); err != nil && log != nil {
		log.Error("commit kafka offset failed", "topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset, "err", err)
	}
}
