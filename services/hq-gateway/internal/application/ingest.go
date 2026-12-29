// Package application 编排行情接入应用用例，通过端口接口调用基础设施适配器，不直接依赖 Kafka。
package application

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// TickPublisher 定义单条 tick 发布端口（由 internal/infrastructure 实现）。
type TickPublisher interface {
	PublishTick(ctx context.Context, t *domain.Tick) error
}

// BatchTickPublisher 定义可选批量发布端口：单次 Kafka WriteMessages 发送整批行情，避免逐条等待确认。
type BatchTickPublisher interface {
	PublishTicks(ctx context.Context, ticks []*domain.Tick) error
}

// IngestService 负责行情批量标准化校验并发布到 tick_raw 主题。
type IngestService struct {
	pub      TickPublisher
	log      *slog.Logger
	accepted *prometheus.CounterVec
	rejected *prometheus.CounterVec
}

// NewIngestService 创建行情接入用例服务并注册接入指标。
func NewIngestService(pub TickPublisher, log *slog.Logger, m *obs.Metrics) *IngestService {
	return &IngestService{
		pub:      pub,
		log:      log,
		accepted: m.Counter("hq_gateway_ticks_accepted_total", "标准化通过的 tick 数"),
		rejected: m.Counter("hq_gateway_ticks_rejected_total", "标准化拒绝的 tick 数"),
	}
}

// Ingest 批量校验并发布行情，返回被拒绝的条数。
// 先过滤整批合法数据，优先调用批量发布端口；若适配器未实现批量接口则退回逐条发布。
func (s *IngestService) Ingest(ctx context.Context, ticks []*domain.Tick) (int, error) {
	rejected := 0
	valid := make([]*domain.Tick, 0, len(ticks))
	for _, t := range ticks {
		if t == nil {
			rejected++
			s.rejected.WithLabelValues().Inc()
			continue
		}
		if err := t.Validate(); err != nil {
			rejected++
			s.rejected.WithLabelValues().Inc()
			continue
		}
		valid = append(valid, t)
	}
	if len(valid) > 0 {
		if bp, ok := s.pub.(BatchTickPublisher); ok {
			if err := bp.PublishTicks(ctx, valid); err != nil {
				return rejected, err
			}
			s.accepted.WithLabelValues().Add(float64(len(valid)))
		} else {
			for _, t := range valid {
				if err := s.pub.PublishTick(ctx, t); err != nil {
					return rejected, err
				}
				s.accepted.WithLabelValues().Inc()
			}
		}
	}
	if rejected > 0 && s.log != nil {
		s.log.Warn("ingest rejected ticks", "count", rejected, "total", len(ticks))
	}
	return rejected, nil
}
