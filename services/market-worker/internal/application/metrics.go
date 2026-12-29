// Package application 编排 market-worker 核心用例：行情合并、路由扇出、tick/K 线推送流水线以及 ClickHouse 批量落库流水线。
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

// PushMetrics 聚合行情与 K 线实时推送 Prometheus 指标（保留 quote_push_* 指标名）。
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

// NewPushMetrics 在服务级注册表上声明并注册全部 quote_push_* 指标。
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

// IngestMetrics 聚合 ClickHouse 批量落库的消费、写入与错误 Prometheus 指标（保留 ingest_* 指标名）。
type IngestMetrics struct {
	TicksIn      *prometheus.CounterVec
	TicksWritten *prometheus.CounterVec
	KlineIn      *prometheus.CounterVec
	KlineWritten *prometheus.CounterVec
	AlertIn      *prometheus.CounterVec
	AlertWritten *prometheus.CounterVec
	WriteErrs    *prometheus.CounterVec
}

// NewIngestMetrics 在服务级注册表上注册全部 ingest_* 指标。
func NewIngestMetrics(m *obs.Metrics) *IngestMetrics {
	return &IngestMetrics{
		TicksIn:      m.Counter("ingest_ticks_consumed_total", "消费 tick 数"),
		TicksWritten: m.Counter("ingest_ticks_written_total", "写入 ClickHouse 行数"),
		KlineIn:      m.Counter("ingest_kline_consumed_total", "消费 snapshot_kline 数"),
		KlineWritten: m.Counter("ingest_kline_written_total", "写入 ClickHouse kline 行数"),
		AlertIn:      m.Counter("ingest_alert_events_consumed_total", "消费 alert_event 数"),
		AlertWritten: m.Counter("ingest_alert_events_written_total", "写入 ClickHouse alert_event_detail 行数"),
		WriteErrs:    m.Counter("ingest_write_errors_total", "写入失败次数"),
	}
}
