package infrastructure

import (
	"log/slog"

	"github.com/hqpush/gate/services/hq-gateway/internal/config"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/eastmoney"
	"github.com/hqpush/gate/services/hq-gateway/internal/infrastructure/source/sim"
)

// NewSourceRegistry 创建内置行情源注册中心，默认注册 sim 与 eastmoney 策略。
func NewSourceRegistry() *source.Registry {
	reg := source.NewRegistry()
	reg.Register("sim", func(cfg config.Config, ingest source.Ingest, log *slog.Logger) source.MarketSource {
		return sim.NewTicker(ingest, log, cfg.SimSymbols, cfg.SimRate, cfg.SimBatch)
	})
	reg.Register("eastmoney", func(cfg config.Config, ingest source.Ingest, log *slog.Logger) source.MarketSource {
		return eastmoney.NewPoller(
			eastmoney.NewClient(), ingest, log,
			cfg.EastSymbols, cfg.EastInterval, cfg.EastMinGap, cfg.EastBackoff, cfg.EastBackoffMax,
			cfg.EastMaxBatch, cfg.EastSession,
		)
	})
	return reg
}
