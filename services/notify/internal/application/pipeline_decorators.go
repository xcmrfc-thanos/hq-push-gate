package application

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/services/notify/internal/domain"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

// QuietHoursFilter 装饰器：拦截处于用户级或端点级静默时段的外部渠道通知。
func QuietHoursFilter(now func() time.Time, skipped *prometheus.CounterVec, log *slog.Logger) DeliveryMiddleware {
	return func(next DeliveryHandler) DeliveryHandler {
		return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
			if req.FlushNow {
				return next.Deliver(ctx, req)
			}
			ts := time.Now()
			if now != nil {
				ts = now()
			}
			if req.CheckUserQ && req.Vip != nil && domain.InQuietHours(req.Vip.QuietHoursJSON, ts) {
				if skipped != nil {
					skipped.WithLabelValues("user").Inc()
				}
				if log != nil {
					log.Info("skipped_quiet_hours: user quiet hours active",
						"user_id", req.Message.UserID, "event_id", req.Message.EventID, "scope", "user")
				}
				return DeliveryResult{Skipped: true, SkipReason: "quiet_hours_user"}, nil
			}
			if req.Endpoint != nil && domain.InQuietHours(req.Endpoint.QuietHoursJSON, ts) {
				if skipped != nil {
					skipped.WithLabelValues("endpoint").Inc()
				}
				if log != nil {
					log.Info("skipped_quiet_hours: endpoint quiet hours active",
						"user_id", req.Message.UserID, "endpoint_id", req.Endpoint.ID, "event_id", req.Message.EventID, "scope", "endpoint")
				}
				return DeliveryResult{Skipped: true, SkipReason: "quiet_hours_endpoint"}, nil
			}
			return next.Deliver(ctx, req)
		})
	}
}

// DigestBatcher 装饰器：当端点配置 batch_window_sec > 0 时，将消息并入短窗口聚合桶延迟合并推送。
func DigestBatcher(digest *DigestManager) DeliveryMiddleware {
	return func(next DeliveryHandler) DeliveryHandler {
		return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
			if !req.FlushNow && digest != nil && req.Endpoint != nil &&
				req.Endpoint.BatchWindowSec > 0 && req.Endpoint.ID != "" && req.DigestItem != nil {
				epCopy := *req.Endpoint
				epCopy.EndpointType = req.Channel
				digest.Add(req.Message.UserID, epCopy.ID, &epCopy, req.Channel, *req.DigestItem)
				return DeliveryResult{QueuedDigest: true}, nil
			}
			return next.Deliver(ctx, req)
		})
	}
}

// RetryPolicy 装饰器：对可重试的临时失败（排除 ErrChannelUnavailable 与非 429 的 4xx 错误）执行最多 3 次退避重试。
func RetryPolicy(retries *prometheus.CounterVec) DeliveryMiddleware {
	return func(next DeliveryHandler) DeliveryHandler {
		return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
			var (
				res DeliveryResult
				err error
			)
			for attempt := 1; attempt <= defaultMaxRetryAttempts; attempt++ {
				res, err = next.Deliver(ctx, req)
				if err == nil {
					return res, nil
				}
				if !isRetryableDeliveryErr(err) || ctx.Err() != nil || attempt == defaultMaxRetryAttempts {
					return res, err
				}
				if retries != nil {
					retries.WithLabelValues(req.Channel).Inc()
				}
				timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return res, err
				case <-timer.C:
				}
			}
			return res, err
		})
	}
}

func isRetryableDeliveryErr(err error) bool {
	if err == nil || errors.Is(err, channel.ErrChannelUnavailable) {
		return false
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "http 429") {
		return true
	}
	if strings.Contains(lower, "http 4") {
		return false
	}
	return true
}

// HealthTracker 装饰器：基于 PostgreSQL 原子自增追踪外部端点连续失败并触发降级与自愈，
// 不在内存中维护无界端点计数表。
func HealthTracker(store DispatchStore, degraded *prometheus.CounterVec, log *slog.Logger) DeliveryMiddleware {
	return func(next DeliveryHandler) DeliveryHandler {
		return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
			res, err := next.Deliver(ctx, req)
			if req.Endpoint == nil || strings.TrimSpace(req.Endpoint.ID) == "" {
				return res, err
			}
			hs, ok := store.(EndpointHealthStore)
			if !ok || hs == nil {
				return res, err
			}
			hctx := context.Background()
			if ctx != nil && ctx.Err() == nil {
				hctx = context.WithoutCancel(ctx)
			}
			hctx, cancel := context.WithTimeout(hctx, 3*time.Second)
			defer cancel()

			if err == nil {
				if herr := hs.RecordEndpointSuccess(hctx, req.Endpoint.ID); herr != nil && log != nil {
					log.Warn("update endpoint health failed", "endpoint_id", req.Endpoint.ID, "err", herr)
				}
				return res, nil
			}
			streak, herr := hs.RecordEndpointFailure(hctx, req.Endpoint.ID, endpointDegradeThreshold)
			if herr != nil {
				if log != nil {
					log.Warn("update endpoint failure health failed", "endpoint_id", req.Endpoint.ID, "err", herr)
				}
				return res, err
			}
			if streak == endpointDegradeThreshold {
				if degraded != nil {
					degraded.WithLabelValues().Inc()
				}
				if log != nil {
					log.Warn("endpoint degraded after consecutive failures",
						"endpoint_id", req.Endpoint.ID, "user_id", req.Endpoint.UserID,
						"consecutive_failures", streak, "health_status", "degraded", "err", err)
				}
			}
			return res, err
		})
	}
}

// SendAuditDecorator 装饰器：记录 notify_send_log 审计日志并上报渠道发送成功/失败指标。
func SendAuditDecorator(store SendLogWriter, registry *channel.SenderRegistry, sent, failed *prometheus.CounterVec, log *slog.Logger) DeliveryMiddleware {
	return func(next DeliveryHandler) DeliveryHandler {
		return DeliveryHandlerFunc(func(ctx context.Context, req *DeliveryRequest) (DeliveryResult, error) {
			res, err := next.Deliver(ctx, req)
			provider := req.Channel
			if registry != nil {
				if s, ok := registry.Get(req.Channel); ok && s != nil {
					provider = s.Name()
				}
			}
			row := &SendLogRow{
				UserID:        req.Message.UserID,
				RuleID:        req.Message.RuleID,
				EventID:       req.Message.EventID,
				Channel:       req.Channel,
				Provider:      provider,
				Recipient:     SanitizeSendLogRecipient(req.Message.Recipient),
				ProviderMsgID: res.ProviderMsgID,
				Status:        "SENT",
			}
			if err != nil {
				row.Status = "FAIL"
				row.Error = err.Error()
				if failed != nil {
					failed.WithLabelValues(req.Channel).Inc()
				}
			} else if sent != nil {
				sent.WithLabelValues(req.Channel).Inc()
			}
			if store != nil {
				if lerr := store.InsertSendLogs(ctx, []*SendLogRow{row}); lerr != nil && log != nil {
					log.Error("insert send log failed", "event_id", req.Message.EventID, "err", lerr)
				}
			}
			return res, err
		})
	}
}
