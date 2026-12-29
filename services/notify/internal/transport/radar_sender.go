package transport

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/hqpush/gate/packages/httpx"
	"github.com/hqpush/gate/services/notify/internal/application"
	"github.com/hqpush/gate/services/notify/internal/infrastructure/channel"
)

// radarDeliver 通过共享 Dispatcher/DirectPipeline 执行配额守卫、重试与发送审计，返回 HTTP 状态码与耗时。
func radarDeliver(ctx context.Context, pipeline application.DeliveryHandler, req *application.DeliveryRequest) (int, int64, error) {
	start := time.Now()
	res, err := pipeline.Deliver(ctx, req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return parseHTTPStatusFromErr(err), latency, err
	}
	if res.Skipped {
		return 0, latency, fmt.Errorf("%w: %s", channel.ErrChannelUnavailable, res.SkipReason)
	}
	return http.StatusOK, latency, nil
}

func parseHTTPStatusFromErr(err error) int {
	if err == nil {
		return http.StatusOK
	}
	msg := err.Error()
	for _, prefix := range []string{"webhook http ", "status "} {
		if idx := strings.Index(msg, prefix); idx >= 0 {
			rest := msg[idx+len(prefix):]
			end := 0
			for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
				end++
			}
			if end > 0 {
				if code, perr := strconv.Atoi(rest[:end]); perr == nil {
					return code
				}
			}
		}
	}
	return 0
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
