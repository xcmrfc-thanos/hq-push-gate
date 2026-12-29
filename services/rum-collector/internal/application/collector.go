// Package application 编排 RUM 事件校验与 Prometheus 指标采集用例。
package application

import (
	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/rum-collector/internal/domain"
)

// Collector 负责校验前端 RUM 事件并写入标准化 Prometheus 指标。
type Collector struct {
	pageLoads      *prometheus.CounterVec
	pageLoadSecs   *prometheus.HistogramVec
	firstScreenSec *prometheus.HistogramVec
	jsErrors       *prometheus.CounterVec
	apiFailures    *prometheus.CounterVec
	events         *prometheus.CounterVec
	rejected       *prometheus.CounterVec
}

// NewCollector 创建 RUM 指标采集用例并注册 rum_* 指标。
func NewCollector(m *obs.Metrics) *Collector {
	return &Collector{
		pageLoads: m.Counter("rum_page_loads_total", "前端页面加载上报数", "app"),
		pageLoadSecs: m.Histogram("rum_page_load_seconds", "前端页面加载耗时（秒）",
			[]float64{0.1, 0.25, 0.5, 1, 2, 3, 5, 8, 10, 15, 30}, "app"),
		firstScreenSec: m.Histogram("rum_first_screen_seconds", "前端首屏/绘制耗时（秒）",
			[]float64{0.1, 0.25, 0.5, 1, 1.5, 2, 3, 5, 8, 10}, "app", "metric"),
		jsErrors:    m.Counter("rum_js_errors_total", "前端 JS 错误/未处理 rejection 数", "app", "kind"),
		apiFailures: m.Counter("rum_api_failures_total", "前端 API 请求失败数", "app", "status_class"),
		events:      m.Counter("rum_events_total", "RUM 接收事件总数", "app", "type"),
		rejected:    m.Counter("rum_events_rejected_total", "RUM 拒绝事件数", "reason"),
	}
}

// Record 校验单条 RUM 事件并按类型打点。
func (c *Collector) Record(ev *domain.Event) error {
	norm, err := ev.ValidateAndNormalize()
	if err != nil {
		return err
	}
	switch norm.Type {
	case domain.TypePageLoad:
		c.pageLoads.WithLabelValues(norm.App).Inc()
		if norm.DurationSec > 0 {
			c.pageLoadSecs.WithLabelValues(norm.App).Observe(norm.DurationSec)
		}
	case domain.TypeFirstScreen:
		c.firstScreenSec.WithLabelValues(norm.App, norm.Metric).Observe(norm.DurationSec)
	case domain.TypeJSError, domain.TypeUnhandledRejection:
		c.jsErrors.WithLabelValues(norm.App, norm.Type).Inc()
	case domain.TypeAPIFailure:
		c.apiFailures.WithLabelValues(norm.App, norm.StatusClass).Inc()
	}
	c.events.WithLabelValues(norm.App, norm.Type).Inc()
	return nil
}

// RecordRejected 记录指定原因的 RUM 拒绝计数。
func (c *Collector) RecordRejected(reason string) {
	c.rejected.WithLabelValues(reason).Inc()
}
