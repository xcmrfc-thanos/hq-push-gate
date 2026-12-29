package transport

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"google.golang.org/protobuf/proto"

	"github.com/hqpush/gate/packages/contract"
	hqv1 "github.com/hqpush/gate/packages/contract/go/hq/v1"
	"github.com/hqpush/gate/packages/obs"
)

const (
	consumeBackoffInitial = 200 * time.Millisecond
	consumeBackoffMax     = 5 * time.Second
	deadLetterBackoffInit = 200 * time.Millisecond
	deadLetterBackoffMax  = 5 * time.Second
)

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

func deadLetterWithBackoff(ctx context.Context, log *slog.Logger, w DeadLetterPublisher,
	source string, key, payload []byte, reason error) error {
	return deadLetterWithBackoffTiming(ctx, log, w, source, key, payload, reason,
		deadLetterBackoffInit, deadLetterBackoffMax)
}

func deadLetterWithBackoffTiming(ctx context.Context, log *slog.Logger, w DeadLetterPublisher,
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

func publishRetryWithBackoff(ctx context.Context, log *slog.Logger, w RawPublisher, source string,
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

func publishRetry(ctx context.Context, w RawPublisher, _ string, m *kafka.Message, evt *hqv1.AlertEvent, counter *prometheus.CounterVec) error {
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
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		return nil
	}
	return nil
}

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
