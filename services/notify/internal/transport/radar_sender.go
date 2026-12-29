package transport

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

type sendLogWriter interface {
	InsertSendLogs(ctx context.Context, logs []*application.SendLogRow) error
}

func radarRetryable(status int, err error) bool {
	if err == nil || errors.Is(err, channel.ErrChannelUnavailable) {
		return false
	}
	if status == http.StatusTooManyRequests || status >= 500 {
		return true
	}
	if status == 0 {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "http 429") || strings.Contains(lower, "http 5") {
			return true
		}
		if strings.Contains(lower, "http 4") {
			return false
		}
		for _, needle := range []string{"invalid", "must be https", "empty", "unsupported", "not configured", "required"} {
			if strings.Contains(lower, needle) {
				return false
			}
		}
		return true
	}
	return false
}

type radarSendOpts struct {
	store       RadarStore
	breaker     *channel.CircuitBreaker
	log         *slog.Logger
	userID      string
	eventID     string
	ruleID      string
	channelName string
	provider    string
	recipient   string
	operation   func(context.Context) (status int, latencyMs int64, providerMsgID string, err error)
}

func radarSend(ctx context.Context, o radarSendOpts) (int, int64, error) {
	if o.breaker != nil && !o.breaker.Allow(ctx, o.channelName, o.userID) {
		err := fmt.Errorf("%w: %s quota exceeded", channel.ErrChannelUnavailable, o.channelName)
		radarLogSend(ctx, o.store, o.log, o.userID, o.eventID, o.ruleID, o.channelName, o.provider, o.recipient, "", "FAIL", err)
		return 0, 0, err
	}
	var (
		status  int
		latency int64
		msgID   string
		err     error
	)
	for attempt := 1; attempt <= 3; attempt++ {
		status, latency, msgID, err = o.operation(ctx)
		if err == nil || !radarRetryable(status, err) || attempt == 3 {
			break
		}
		if o.log != nil {
			o.log.Warn("radar push retry", "channel", o.channelName, "event_id", o.eventID, "attempt", attempt, "status", status, "err", err)
		}
		timer := time.NewTimer(time.Duration(attempt) * 250 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			attempt = 3
		case <-timer.C:
		}
	}
	if err == nil && o.breaker != nil {
		o.breaker.Confirm(ctx, o.channelName, o.userID)
	}
	rowStatus := "SENT"
	if err != nil {
		rowStatus = "FAIL"
	}
	radarLogSend(ctx, o.store, o.log, o.userID, o.eventID, o.ruleID, o.channelName, o.provider, o.recipient, msgID, rowStatus, err)
	return status, latency, err
}

func radarLogSend(ctx context.Context, store RadarStore, log *slog.Logger, userID, eventID, ruleID,
	channelName, provider, recipient, providerMsgID, status string, sendErr error) {
	writer, ok := store.(sendLogWriter)
	if !ok || writer == nil {
		return
	}
	row := &application.SendLogRow{
		UserID: userID, RuleID: ruleID, EventID: eventID, Channel: channelName,
		Provider: provider, Recipient: application.SanitizeSendLogRecipient(recipient),
		ProviderMsgID: providerMsgID, Status: status,
	}
	if sendErr != nil {
		row.Error = sendErr.Error()
	}
	if err := writer.InsertSendLogs(ctx, []*application.SendLogRow{row}); err != nil && log != nil {
		log.Error("insert radar send log failed", "event_id", eventID, "err", err)
	}
}

func firstEndpointByType(ctx context.Context, store RadarStore, userID, wantType string) (*application.WebhookEndpointRow, error) {
	eps, err := store.WebhookEndpointsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	for _, ep := range eps {
		if ep == nil {
			continue
		}
		epType := channel.NormalizeChannelName(ep.EndpointType)
		if epType == "" {
			epType = "webhook"
		}
		if epType == wantType {
			return ep, nil
		}
	}
	return nil, nil
}

func writeRadarResponse(c *gin.Context, errPrefix string, status int, latencyMs int64, err error) {
	if err != nil {
		c.JSON(http.StatusBadGateway, map[string]any{
			"code": 50312,
			"msg":  errPrefix + ": " + err.Error(),
			"data": map[string]any{"delivered": false, "status_code": status, "latency_ms": latencyMs, "error": err.Error()},
		})
		return
	}
	httpx.GinOK(c, http.StatusOK, map[string]any{"delivered": true, "status_code": status, "latency_ms": latencyMs})
}

func formatRadarSummaryText(name, eventType, market string, items []RadarSymbolItem, tsMs int64) string {
	action := "新入池"
	if eventType == "radar_exit" {
		action = "离池"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "【策略雷达·%s】%s（%s）\n时间：%s\n本次%s %d 只标的：\n",
		action, name, market, time.UnixMilli(tsMs).Format("2006-01-02 15:04:05"), action, len(items))
	limit := len(items)
	if limit > 10 {
		limit = 10
	}
	for i := 0; i < limit; i++ {
		it := items[i]
		label := it.Symbol
		if it.Name != "" {
			label = it.Name + "(" + it.Symbol + ")"
		}
		fmt.Fprintf(&sb, "- %s 价 %.2f 涨跌 %+.2f%%", label, it.Last, it.Pct)
		if it.HitReason != "" {
			fmt.Fprintf(&sb, "｜%s", it.HitReason)
		}
		sb.WriteByte('\n')
	}
	if len(items) > limit {
		fmt.Fprintf(&sb, "…其余 %d 只省略\n", len(items)-limit)
	}
	return sb.String()
}
