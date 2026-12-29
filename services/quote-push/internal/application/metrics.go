package application

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
)

// TickE2ELatencyBuckets 定义 quote_push_tick_e2e_latency_ms 直方图桶（毫秒）。
var TickE2ELatencyBuckets = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2000}

// TickE2ELatencyMs 计算端到端延迟（毫秒）；未来时钟偏移导致的负值收敛为 0。
func TickE2ELatencyMs(nowMs, tickTimestampMs int64) float64 {
	d := nowMs - tickTimestampMs
	if d < 0 {
		return 0
	}
	return float64(d)
}

// PushMetrics 聚合 quote-push 的行情与 K 线推送 Prometheus 指标。
type PushMetrics struct {
	Consumed       *prometheus.CounterVec
	Published      *prometheus.CounterVec
	SnapErrs       *prometheus.CounterVec
	RouteErrs      *prometheus.CounterVec
	QueueDepth     *prometheus.GaugeVec
	TickE2ELatency *prometheus.HistogramVec
	MergedTicks    *prometheus.CounterVec
	KlineConsumed  *prometheus.CounterVec
	KlinePublished *prometheus.CounterVec
	KlineCurErrs   *prometheus.CounterVec
}

// NewPushMetrics 在服务级注册表上声明并注册全部 quote-push 指标。
func NewPushMetrics(m *obs.Metrics) *PushMetrics {
	return &PushMetrics{
		Consumed:       m.Counter("quote_push_ticks_consumed_total", "消费的 tick 数"),
		Published:      m.Counter("quote_push_ws_push_messages_total", "写入 ws_push 的消息数", "slot"),
		SnapErrs:       m.Counter("quote_push_snapshot_errors_total", "Redis 快照写失败次数"),
		RouteErrs:      m.Counter("quote_push_route_errors_total", "路由解析失败次数"),
		QueueDepth:     m.Gauge("quote_push_queue_depth", "待刷/待扇出缓冲深度（合并窗口待 flush 标的数）"),
		TickE2ELatency: m.Histogram("quote_push_tick_e2e_latency_ms", "tick 端到端延迟（毫秒）", TickE2ELatencyBuckets),
		MergedTicks:    m.Counter("quote_push_merged_ticks_total", "行情合并省流 tick 数"),
		KlineConsumed:  m.Counter("quote_push_klines_consumed_total", "消费的闭合 K 线数"),
		KlinePublished: m.Counter("quote_push_kline_ws_push_total", "K 线写入 ws_push 条数", "slot"),
		KlineCurErrs:   m.Counter("quote_push_kline_cur_write_errors_total", "Redis kline:cur 写失败次数"),
	}
}
