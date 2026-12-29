package application

import (
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
)

// TotalGauge 并发安全的在线连接数仪表（无锁原子计数 + Prometheus Gauge）。
type TotalGauge struct {
	g prometheus.Gauge
	v atomic.Int64
}

// NewTotalGauge 创建包装 Prometheus Gauge 的连接数仪表。
func NewTotalGauge(g prometheus.Gauge) *TotalGauge { return &TotalGauge{g: g} }

// Add 以增量方式更新连接数并同步到 Prometheus Gauge。
func (t *TotalGauge) Add(n int) {
	t.v.Add(int64(n))
	if t.g != nil {
		t.g.Add(float64(n))
	}
}

// Value 返回当前在线连接数快照。
func (t *TotalGauge) Value() int { return int(t.v.Load()) }

// GatewayMetrics ws-gateway Prometheus 业务指标集合（规范见 docs/ops/observability/observability.md）。
type GatewayMetrics struct {
	Connections   *TotalGauge
	SlowDrops     *prometheus.CounterVec
	PushLatency   *prometheus.HistogramVec
	QuoteFrames   *prometheus.CounterVec
	AlertPushes   *prometheus.CounterVec
	KlineFrames   *prometheus.CounterVec
	StaleSkipped  *prometheus.CounterVec
	AcksOk        *prometheus.CounterVec
	AcksFailed    *prometheus.CounterVec
	ConnsRejected *prometheus.CounterVec
	PingsSent     *prometheus.CounterVec
}

// NewGatewayMetrics 在 obs.Metrics 注册表上声明全部 ws-gateway 业务指标并设置连接上限仪表。
func NewGatewayMetrics(m *obs.Metrics, maxConns int) *GatewayMetrics {
	gm := &GatewayMetrics{
		Connections: NewTotalGauge(m.Gauge("ws_connections", "当前实例 WS 在线连接数").WithLabelValues()),
		SlowDrops:   m.Counter("ws_slow_consumer_drops_total", "慢消费者队列满丢弃数（按套餐档位与消息类型）", "tier", "msg_type"),
		PushLatency: m.Histogram("ws_push_e2e_latency_ms", "行情/告警 WS 下行端到端延迟（毫秒）",
			[]float64{5, 10, 25, 50, 100, 250, 500, 1000, 1500, 3000, 5000, 10000}),
		QuoteFrames:   m.Counter("ws_quote_frames_total", "行情帧数"),
		AlertPushes:   m.Counter("ws_alert_pushes_total", "告警推送数"),
		KlineFrames:   m.Counter("ws_kline_frames_total", "K 线闭合推送数"),
		StaleSkipped:  m.Counter("ws_stale_messages_total", "fencing 过滤的旧实例消息数"),
		AcksOk:        m.Counter("ws_acks_forwarded_total", "成功转发的 ACK 数"),
		AcksFailed:    m.Counter("ws_acks_failed_total", "转发失败的 ACK 数"),
		ConnsRejected: m.Counter("ws_connections_rejected_total", "因实例连接上限或摘流拒绝的连接数"),
		PingsSent:     m.Counter("ws_pings_sent_total", "服务端主动发送的 keepalive ping 数"),
	}
	m.Gauge("ws_connection_limit", "单实例最大连接数配置").WithLabelValues().Set(float64(maxConns))
	return gm
}
