// Package application 用例编排；通过接口调用适配器，不直接依赖 Kafka。
package application

import (
	"context"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/hqpush/gate/packages/obs"
	"github.com/hqpush/gate/services/hq-gateway/internal/domain"
)

// TickPublisher 仓储接口（internal/repository 实现）。
type TickPublisher interface {
	PublishTick(ctx context.Context, t *domain.Tick) error
}

// BatchTickPublisher 可选批量发布接口：一次 Kafka WriteMessages 发送整个 HTTP/源批次，
// 避免逐 tick 同步等待 broker ack。
type BatchTickPublisher interface {
	PublishTicks(ctx context.Context, ticks []*domain.Tick) error
}

// IngestService 行情接入用例：标准化校验后发布到 tick_raw。
type IngestService struct {
	pub      TickPublisher
	log      *slog.Logger
	accepted *prometheus.CounterVec
	rejected *prometheus.CounterVec
}

func NewIngestService(pub TickPublisher, log *slog.Logger, m *obs.Metrics) *IngestService {
	return &IngestService{
		pub:      pub,
		log:      log,
		accepted: m.Counter("hq_gateway_ticks_accepted_total", "标准化通过的 tick 数"),
		rejected: m.Counter("hq_gateway_ticks_rejected_total", "标准化拒绝的 tick 数"),
	}
}

// Ingest 批量标准化并发布；返回被拒绝的数量。
// 先校验整批，再优先走批量发布（一次网络往返）；不支持批量时退回逐条发布。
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
	if rejected > 0 {
		s.log.Warn("ingest rejected ticks", "count", rejected, "total", len(ticks))
	}
	return rejected, nil
}
